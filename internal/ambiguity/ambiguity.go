// Package ambiguity holds the read-only general-ambiguity-via-sampling prober.
// It is the THIRD read-only question channel,
// a SIBLING to internal/interpret and internal/actionidentity: a separate
// question channel that NEVER writes defects or touches verdicts. It covers the
// "ambiguity" class of requirements analysis — "the same sentence has two plausible
// interpretations; two developers would implement it differently."
//
// The signal is DISPERSION of the model's own lift. The agreement gate
// (internal/lift) already lifts each paragraph N times and retains the full
// sampled set including the disagreeing samples (lift.LiftResult.Samples). The
// agreement gate is the PLURALITY consumer of those samples; this prober is the
// DISPERSION consumer of the SAME samples: cluster a paragraph's retained samples
// by their whole-set structural signature, and emit a question when ≥2 clusters
// each have material support. No new LLM calls; the only new compute is in-memory
// clustering.
//
// THE DELIBERATE DIFFERENCE from the sibling probers: this prober is NOT
// solver-gated. interpret.Probe and actionidentity.Probe assert "there IS a
// would-be contradiction" — a logical claim z3 must prove. This prober asserts
// "the model could not decide which structure this sentence has" — an EMPIRICAL
// claim the retained sample histogram IS the evidence for. There is nothing for
// z3 to prove; so this is the ONE channel that surfaces questions even on a
// z3-absent run.
//
// READ-ONLY invariant: Probe returns only Questions. It never constructs a
// defect.Defect and is never consulted by the classifier. defects[],
// paragraphs[] verdicts, and coverage are byte-identical with or without it.
package ambiguity

import (
	"math"
	"sort"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lift"
)

// MinSamples is the floor on N (successful retained samples) below which
// dispersion is not measurable: a 1- or 2-sample split is noise, not entropy.
// Separate from the support floor K=ceil(N/3): K alone would let two singleton
// readings fire at N=2 (K=1), so N>=3 is an explicit gate
const MinSamples = 3

// MaxReadings caps the number of readings a single question carries (the
// qualifying clusters, support-descending). It keeps an N=9-all-distinct
// pathological paragraph from rendering nine sides.
const MaxReadings = 4

// Reading is one structural reading of a paragraph: a cluster of retained
// samples that share a whole-set signature. Signature is the cluster key
// (lift.WholeSetSignature); Support is the count of samples carrying it;
// Constraints is the canonical constraint set for the reading (rendered into the
// question so the author sees the structure each reading implies).
type Reading struct {
	Signature   string
	Support     int
	Constraints []dsl.Constraint
}

// Question is the internal carrier for one surfaced ambiguity (the report layer
// maps it to the locked Question{id, kind, sides, options} contract shape).
// ParagraphHash locates the paragraph; SampleCount is N; DisagreeAxis is a
// human label for WHICH axis the readings diverge on (labeling only — the
// cluster identity is each reading's Signature); Readings are the ≥2 qualifying
// clusters in support-descending then signature-ascending order.
type Question struct {
	ParagraphHash string
	SampleCount   int
	DisagreeAxis  string
	Readings      []Reading
}

// Probe returns the ambiguity questions for doc. It is pure, deterministic, and
// READ-ONLY: it never mutates doc and never produces a defect. It walks
// doc.Paragraphs in document order (determinism), looks up each paragraph's
// retained samples in samplesByHash, clusters them by lift.WholeSetSignature,
// and emits a Question per paragraph that passes the threshold:
//
//	N = len(samplesByHash[hash]) successful samples
//	K = ceil(N / 3) = the minimum support a reading needs to count as "stable"
//	EMIT iff, after clustering, at least TWO distinct clusters each have
//	     support >= K, and N >= MinSamples.
//
// The single-cluster (all samples agree → unambiguous), one-dominant-plus-outlier
// (the outlier's support < K), and identical-sample (temp 0 → one signature)
// cases all fall out of this rule with zero questions — no special-casing. With
// no retained samples for a paragraph (cache hit, or RetainSamples off) the
// paragraph contributes nothing.
func Probe(doc dsl.Document, samplesByHash map[string][]dsl.Paragraph) []Question {
	if len(samplesByHash) == 0 {
		return nil
	}
	var out []Question
	for _, p := range doc.Paragraphs {
		samples := samplesByHash[p.Hash]
		n := len(samples)
		if n < MinSamples {
			continue
		}
		readings := clusterReadings(samples)
		k := supportFloor(n)
		qualifying := readings[:0:0]
		for _, r := range readings {
			if r.Support >= k {
				qualifying = append(qualifying, r)
			}
		}
		if len(qualifying) < 2 {
			continue
		}
		if len(qualifying) > MaxReadings {
			qualifying = qualifying[:MaxReadings]
		}
		out = append(out, Question{
			ParagraphHash: p.Hash,
			SampleCount:   n,
			DisagreeAxis:  lift.DisagreementAxis(repOf(qualifying[0]), repOf(qualifying[1])),
			Readings:      qualifying,
		})
	}
	return out
}

// supportFloor is K = ceil(N/3): the minimum support a reading needs to count as
// "stable", sized so the canonical --lift-samples 3 lets a clean 2-vs-1 surface
// while at higher N a single stray sample (support 1 < ceil(N/3) for N>=4) is
// rejected.
func supportFloor(n int) int {
	return int(math.Ceil(float64(n) / 3.0))
}

// clusterReadings groups the samples by lift.WholeSetSignature — the EXACT
// equivalence the agreement gate's pluralityGroup uses, so the prober and the
// grade never disagree about what "the same reading" means — and returns one
// Reading per distinct signature. The result is sorted support-descending then
// signature-ascending, deterministic the same way pluralityGroup's selection is
// (sort signatures, pick in that order): identical samples → identical readings.
func clusterReadings(samples []dsl.Paragraph) []Reading {
	type cluster struct {
		support int
		rep     dsl.Paragraph
	}
	bySig := make(map[string]*cluster, len(samples))
	for _, s := range samples {
		sig := lift.WholeSetSignature(s)
		if c, ok := bySig[sig]; ok {
			c.support++
		} else {
			bySig[sig] = &cluster{support: 1, rep: s}
		}
	}

	readings := make([]Reading, 0, len(bySig))
	for sig, c := range bySig {
		readings = append(readings, Reading{
			Signature:   sig,
			Support:     c.support,
			Constraints: lift.CanonicaliseConstraints(c.rep.Constraints),
		})
	}
	sort.Slice(readings, func(i, j int) bool {
		if readings[i].Support != readings[j].Support {
			return readings[i].Support > readings[j].Support
		}
		return readings[i].Signature < readings[j].Signature
	})
	return readings
}

// repOf reconstructs a one-paragraph carrier of a reading's canonical
// constraints so lift.DisagreementAxis can walk the two readings' constraint
// sets to label the divergence axis. Only the Constraints field is read by the
// axis walk, so the provenance fields are intentionally left zero.
func repOf(r Reading) dsl.Paragraph {
	return dsl.Paragraph{Constraints: r.Constraints}
}
