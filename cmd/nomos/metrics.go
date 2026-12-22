package main

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/to-lose-letrec/nomos/internal/check"
)

// Metrics is the Prometheus instrumentation for the serve surface. It is the
// SOLE home of the prometheus client dependency in this codebase: the import is
// confined to cmd/nomos so the internal/ pipeline stays observability-free and
// embeddable (a library consumer links no metrics machinery). serve.go owns a
// single Metrics value, constructed once at startup against a private registry,
// and calls RecordCheck / RecordError around each pipeline invocation.
//
// Every collector is named with the nomos_ prefix so the serve surface owns a
// clean, greppable namespace. The label sets are deliberately MINIMAL and
// BOUNDED — status is the two-value {ok,error}, backend is the
// server-configured backend string (one value per process) — so cardinality
// stays constant and the series never explode under load. The histograms split
// the two pipeline phases (LLM lift vs. z3 solve) because they have very
// different latency profiles and an operator wants to attribute slowness to the
// right phase.
type Metrics struct {
	// reg is the registry every collector below is registered against, held so
	// Handler can serve exactly this set (and only this set) rather than the
	// process-global default registry. A private registry keeps the /metrics
	// output deterministic and free of unrelated default collectors.
	reg *prometheus.Registry

	// checkRequests counts every completed check attempt, partitioned by
	// outcome and backend. status="ok" is incremented by RecordCheck (the
	// pipeline returned a Result); status="error" by RecordError (the pipeline
	// returned an error before producing a Result). backend lets a multi-backend
	// deployment attribute request volume and error rate to each model source.
	checkRequests *prometheus.CounterVec

	// liftSeconds and solveSeconds observe the wall-clock duration of the two
	// distinct, separately-tunable pipeline phases. They are plain Histograms
	// (no labels): the phase is encoded in the metric name, and adding the
	// backend label here would multiply the bucket series for little operational
	// gain (backend selection is process-wide). DefBuckets covers the
	// sub-second-to-tens-of-seconds range that lift (network LLM call) and solve
	// (z3, 30s per-solve cap) actually occupy.
	liftSeconds  prometheus.Histogram
	solveSeconds prometheus.Histogram

	// cacheHits and cacheMisses track lift-cache effectiveness, fed from
	// check.Result.LiftStats (Cached and Lifted respectively). They are the
	// incrementality signal at the fleet level — a low hit ratio means revisions
	// are re-lifting paragraphs that should have been served from cache. No
	// labels: cache effectiveness is a property of the whole server, not a
	// per-backend split.
	cacheHits   prometheus.Counter
	cacheMisses prometheus.Counter

	// defects and questions count the analytical output volume: total proven
	// defects surfaced and total questions raised (interpret + action-identity)
	// across all checks. They are running totals, not per-check gauges, so a
	// rate() over them shows defect/question discovery throughput. No labels:
	// these are aggregate signal counts, not partitioned by outcome.
	defects   prometheus.Counter
	questions prometheus.Counter

	// coverageLoss counts checks where the lift dropped at least one paragraph
	// (check.Result.CoverageLoss.DistinctDropped > 0). It is a per-check event
	// counter (incremented at most once per RecordCheck), NOT a count of dropped
	// paragraphs — the operational question is "how often did a check lose
	// coverage", which a rate() over this answers directly. It uses the
	// presentation-policy-FREE DistinctDropped signal (not the caller's High
	// predicate), so the metric reflects the pipeline fact, not a rendering
	// decision.
	coverageLoss prometheus.Counter

	// checkErrors counts pipeline errors, partitioned by backend. It is the
	// error half of checkRequests broken out as a first-class series so an
	// operator can alert on the absolute error count without computing a
	// difference. RecordError increments BOTH this and checkRequests{status=
	// "error"} so the two stay consistent. backend attributes the failure to its
	// model source (e.g. an LLM backend outage).
	checkErrors *prometheus.CounterVec
}

// NewMetrics constructs every collector and registers it on reg, returning the
// Metrics handle serve.go threads through the request path. promauto.With(reg)
// is used uniformly so each collector is constructed AND registered in one call
// against the supplied registry — one consistent registration style, no mixed
// MustRegister. The registry is held on the struct so Handler can serve exactly
// this collector set. A nil or already-populated registry will panic on
// duplicate registration, which is the intended fail-fast for a misconfigured
// startup (the same posture as the rest of serve's startup wiring).
func NewMetrics(reg *prometheus.Registry) *Metrics {
	factory := promauto.With(reg)
	return &Metrics{
		reg: reg,
		checkRequests: factory.NewCounterVec(prometheus.CounterOpts{
			Name: "nomos_check_requests_total",
			Help: "Total check requests, partitioned by outcome (ok|error) and backend.",
		}, []string{"status", "backend"}),
		liftSeconds: factory.NewHistogram(prometheus.HistogramOpts{
			Name:    "nomos_lift_seconds",
			Help:    "Wall-clock duration of the LLM lift phase, in seconds.",
			Buckets: prometheus.DefBuckets,
		}),
		solveSeconds: factory.NewHistogram(prometheus.HistogramOpts{
			Name:    "nomos_solve_seconds",
			Help:    "Wall-clock duration of the z3 solve phase, in seconds.",
			Buckets: prometheus.DefBuckets,
		}),
		cacheHits: factory.NewCounter(prometheus.CounterOpts{
			Name: "nomos_cache_hits_total",
			Help: "Total paragraphs served from the lift cache.",
		}),
		cacheMisses: factory.NewCounter(prometheus.CounterOpts{
			Name: "nomos_cache_misses_total",
			Help: "Total paragraphs freshly lifted (cache misses).",
		}),
		defects: factory.NewCounter(prometheus.CounterOpts{
			Name: "nomos_defects_total",
			Help: "Total proven defects surfaced across all checks.",
		}),
		questions: factory.NewCounter(prometheus.CounterOpts{
			Name: "nomos_questions_total",
			Help: "Total questions raised (interpret + action-identity) across all checks.",
		}),
		coverageLoss: factory.NewCounter(prometheus.CounterOpts{
			Name: "nomos_coverage_loss_total",
			Help: "Total checks that dropped at least one paragraph during lift.",
		}),
		checkErrors: factory.NewCounterVec(prometheus.CounterOpts{
			Name: "nomos_check_errors_total",
			Help: "Total pipeline errors, partitioned by backend.",
		}, []string{"backend"}),
	}
}

// RecordCheck records one SUCCESSFUL check (the pipeline returned a Result). It
// observes the two phase histograms, folds the lift-cache split into the cache
// counters, accumulates the defect/question output volume, flags a coverage-loss
// event when the run dropped any paragraph, and increments the ok request
// counter for backend. liftDur/solveDur are passed in by serve.go (measured
// around the phases) rather than read from the Result, so this stays decoupled
// from whether check.Result carries timing fields.
func (m *Metrics) RecordCheck(res check.Result, liftDur, solveDur time.Duration, backend string) {
	m.liftSeconds.Observe(liftDur.Seconds())
	m.solveSeconds.Observe(solveDur.Seconds())

	// LiftStats.Cached/Lifted partition the paragraphs by cache outcome; they
	// sum to LiftStats.Total, so adding both here cannot double-count.
	m.cacheHits.Add(float64(res.LiftStats.Cached))
	m.cacheMisses.Add(float64(res.LiftStats.Lifted))

	m.defects.Add(float64(len(res.Defects)))
	m.questions.Add(float64(len(res.Questions) + len(res.ActionIdentityQuestions)))

	// Coverage loss is a per-check EVENT: increment once when the pipeline
	// dropped at least one distinct paragraph. DistinctDropped is the
	// presentation-policy-free signal (the caller's High predicate folds in the
	// post-filter defect count and is a rendering decision, not a pipeline fact).
	if res.CoverageLoss.DistinctDropped > 0 {
		m.coverageLoss.Inc()
	}

	m.checkRequests.WithLabelValues("ok", backend).Inc()
}

// RecordError records one FAILED check (the pipeline returned an error before a
// Result). It increments both the dedicated error counter and the error-labelled
// request counter for backend, keeping the two consistent so an operator can use
// either the absolute error count or the ok/error request ratio.
func (m *Metrics) RecordError(backend string) {
	m.checkErrors.WithLabelValues(backend).Inc()
	m.checkRequests.WithLabelValues("error", backend).Inc()
}

// Handler returns an http.Handler that serves the Prometheus exposition format
// for THIS Metrics' registry (not the process-global default), so /metrics
// exposes exactly the nomos_ collectors above. serve.go mounts it on a route.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{})
}
