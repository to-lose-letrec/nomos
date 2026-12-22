package main

import (
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/to-lose-letrec/nomos/internal/actionidentity"
	"github.com/to-lose-letrec/nomos/internal/check"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/interpret"
)

// TestNewMetricsRecordCheckFoldsResultIntoCollectors builds a synthetic
// check.Result with KNOWN counts on every signal RecordCheck folds — cache
// split, defects, the two question channels, and a coverage-loss event — then
// asserts each collector landed exactly the value the Result implies. The
// counts are deliberately all-distinct (Cached=3, Lifted=2, 2 defects, 1+1
// questions) so a mis-wired collector (e.g. cacheHits fed Lifted) cannot pass
// by coincidence.
func TestNewMetricsRecordCheckFoldsResultIntoCollectors(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewMetrics(reg)

	res := check.Result{
		LiftStats: check.LiftStats{Total: 5, Cached: 3, Lifted: 2},
		// len() is all RecordCheck reads off these slices, so zero-value
		// elements are sufficient and keep the fixture minimal.
		Defects:                 []defect.Defect{{}, {}},
		Questions:               []interpret.Question{{}},
		ActionIdentityQuestions: []actionidentity.Question{{}},
		CoverageLoss:            check.CoverageLoss{TotalParagraphs: 5, DistinctDropped: 1},
	}

	m.RecordCheck(res, 100*time.Millisecond, 250*time.Millisecond, "stub")

	if got := testutil.ToFloat64(m.cacheHits); got != 3 {
		t.Errorf("cache_hits_total = %v, want 3 (LiftStats.Cached)", got)
	}
	if got := testutil.ToFloat64(m.cacheMisses); got != 2 {
		t.Errorf("cache_misses_total = %v, want 2 (LiftStats.Lifted)", got)
	}
	if got := testutil.ToFloat64(m.defects); got != 2 {
		t.Errorf("defects_total = %v, want 2 (len(Defects))", got)
	}
	if got := testutil.ToFloat64(m.questions); got != 2 {
		t.Errorf("questions_total = %v, want 2 (len(Questions)+len(ActionIdentityQuestions))", got)
	}
	if got := testutil.ToFloat64(m.coverageLoss); got != 1 {
		t.Errorf("coverage_loss_total = %v, want 1 (per-check event, DistinctDropped>0)", got)
	}

	// check_requests_total{status="ok",backend="stub"} == 1. Asserted via
	// GatherAndCompare so the label set is part of the assertion, not just the
	// aggregate value.
	const wantOK = `
# HELP nomos_check_requests_total Total check requests, partitioned by outcome (ok|error) and backend.
# TYPE nomos_check_requests_total counter
nomos_check_requests_total{backend="stub",status="ok"} 1
`
	if err := testutil.GatherAndCompare(reg, strings.NewReader(wantOK), "nomos_check_requests_total"); err != nil {
		t.Errorf("check_requests_total{status=ok,backend=stub}: %v", err)
	}

	// Each histogram observed exactly one sample. CollectAndCount over the
	// histogram counts emitted metric series; a Histogram emits a fixed family,
	// so we assert the sample count via the _count series gathered from the
	// registry instead.
	if err := testutil.CollectAndCompare(m.liftSeconds, strings.NewReader(`
# HELP nomos_lift_seconds Wall-clock duration of the LLM lift phase, in seconds.
# TYPE nomos_lift_seconds histogram
nomos_lift_seconds_bucket{le="0.005"} 0
nomos_lift_seconds_bucket{le="0.01"} 0
nomos_lift_seconds_bucket{le="0.025"} 0
nomos_lift_seconds_bucket{le="0.05"} 0
nomos_lift_seconds_bucket{le="0.1"} 1
nomos_lift_seconds_bucket{le="0.25"} 1
nomos_lift_seconds_bucket{le="0.5"} 1
nomos_lift_seconds_bucket{le="1"} 1
nomos_lift_seconds_bucket{le="2.5"} 1
nomos_lift_seconds_bucket{le="5"} 1
nomos_lift_seconds_bucket{le="10"} 1
nomos_lift_seconds_bucket{le="+Inf"} 1
nomos_lift_seconds_sum 0.1
nomos_lift_seconds_count 1
`)); err != nil {
		t.Errorf("lift_seconds histogram: %v", err)
	}

	// solve histogram: just assert it observed exactly one sample (the _count),
	// which is the load-bearing claim; bucket layout is covered by lift above.
	if got := histogramSampleCount(t, reg, "nomos_solve_seconds"); got != 1 {
		t.Errorf("solve_seconds observed %d samples, want 1", got)
	}
}

// TestRecordErrorBumpsBothErrorCounters locks the both-counters invariant
// documented on RecordError: one failed check increments the dedicated
// check_errors_total{backend} AND check_requests_total{status="error",backend},
// keeping the two consistent (an operator may alert on either). It also asserts
// the ok counter stays at zero so an error is never miscounted as a success.
func TestRecordErrorBumpsBothErrorCounters(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewMetrics(reg)

	m.RecordError("fireworks")

	const want = `
# HELP nomos_check_errors_total Total pipeline errors, partitioned by backend.
# TYPE nomos_check_errors_total counter
nomos_check_errors_total{backend="fireworks"} 1
# HELP nomos_check_requests_total Total check requests, partitioned by outcome (ok|error) and backend.
# TYPE nomos_check_requests_total counter
nomos_check_requests_total{backend="fireworks",status="error"} 1
`
	if err := testutil.GatherAndCompare(reg, strings.NewReader(want),
		"nomos_check_errors_total", "nomos_check_requests_total"); err != nil {
		t.Errorf("RecordError both-counters invariant: %v", err)
	}
}

// histogramSampleCount gathers the registry and returns the observed sample
// count (_count) of the named histogram. It reads the count off the gathered
// metric family rather than re-parsing exposition text, so a bucket-layout
// change does not make the assertion brittle.
func histogramSampleCount(t *testing.T, reg *prometheus.Registry, name string) uint64 {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	for _, fam := range families {
		if fam.GetName() != name {
			continue
		}
		metrics := fam.GetMetric()
		if len(metrics) != 1 {
			t.Fatalf("%s: %d metric(s), want 1", name, len(metrics))
		}
		h := metrics[0].GetHistogram()
		if h == nil {
			t.Fatalf("%s: not a histogram", name)
		}
		return h.GetSampleCount()
	}
	t.Fatalf("%s: not found in gathered families", name)
	return 0
}
