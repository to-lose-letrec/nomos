package lift

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// repairLifter is an OPTIONAL capability a backend LLMClient may implement to
// support one bounded retry-with-feedback when a sample fails to parse even
// after type-coercion. It is an unexported local implementation detail of the
// agreement gate, deliberately NOT part of the public LLMClient interface:
// clients that don't implement it (anthropic, stubs) simply skip the repair
// path. *FireworksClient implements it (see fireworks.go).
type repairLifter interface {
	LiftRepair(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string, priorOutput string, validationErr string) (string, error)
}

// censusLifter is the OPTIONAL capability that closes the census runtime seam: a
// backend that implements it receives the document-level census per call and
// folds it into the assembled prompt (BuildPromptCensus). It is the census
// analogue of repairLifter — an unexported agreement-gate detail, NOT part of
// the public LLMClient interface, so widening it churns no test fake or stub. The production clients (*FireworksClient, *AnthropicClient)
// implement it; sampleAndAgree prefers LiftWithCensus when the client satisfies
// this interface AND opts.Census is non-empty, and falls back to plain Lift
// otherwise — so a census-absent run is unchanged.
//
// Passing the census per call (rather than stashing it on a client field)
// keeps the client free of per-run mutable state: the same client value can
// serve concurrent files with different censuses without a data race.
type censusLifter interface {
	LiftWithCensus(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, census canon.Census, schema string) (string, error)
}

// liftOnce performs one per-sample lift, routing through the census-aware path
// when the client supports it and a non-empty census is offered, and through
// the plain Lift otherwise. This is the single seam where opts.Census reaches
// the client and thus BuildPromptCensus; centralising it keeps the sample loop
// from re-deciding the route on every iteration.
func liftOnce(ctx context.Context, opts Options, chunk parse.Chunk) (string, error) {
	if cl, ok := opts.LLMClient.(censusLifter); ok && !censusEmpty(opts.Census) {
		return cl.LiftWithCensus(ctx, chunk, opts.Vocab, opts.Census, dsl.JSONSchema())
	}
	return opts.LLMClient.Lift(ctx, chunk, opts.Vocab, dsl.JSONSchema())
}

// censusEmpty reports whether a census carries no offerable entry, in which
// case the census-aware path is skipped and the run is byte-identical to the
// pre-census behaviour. Mirrors the emptiness check renderCensusBlocks uses.
func censusEmpty(c canon.Census) bool {
	return len(c.Actors) == 0 && len(c.Acts) == 0 && len(c.Quantities) == 0
}

// DefaultSampleCount is the N for the agreement gate when Options.SampleCount
// is left at its zero value. Three samples is the canonical sample-and-vote
// size: cheap enough to be defensible, redundant enough to catch the
// same-concept-different-words drift seen in practice. SampleCount=1
// disables the gate (single-call behaviour).
const DefaultSampleCount = 3

// sampleAndAgree handles the N-sample agreement gate for a single chunk.
// Returns either:
//   - a canonical paragraph and nil diagnostic (samples agreed; first
//     sample returned), or
//   - a shell paragraph (provenance only, no constraints) and a non-nil
//     diagnostic explaining why the lift was dropped, or
//   - an error if something at the gate-mechanism level failed (these
//     never happen currently; the helper always surfaces problems as
//     diagnostics so the outer pipeline keeps running on other files).
//
// The third return value is the slice of SUCCESSFUL samples (error/
// unparseable samples excluded), each with provenance already normalised
// from the chunk. It is returned regardless of mode so callers that opted
// into Options.RetainSamples can keep the full sampled set — including
// the disagreeing samples, not just the plurality representative. Callers
// that did not opt in simply ignore it. The slice is independent of the
// agreement/plurality decision: returning it never alters which paragraph
// or diagnostic the gate produces.
//
// The function always normalises the lifted paragraph's provenance fields
// from the chunk so trivial LLM-side drift (echoing wrong hashes/lines)
// doesn't count as disagreement.
// acceptSample turns one raw model response into a paragraph, or says why it
// is refused: the response does not parse (llm_response_unparseable), or it
// parses but is not a reading of this paragraph (lift_ungrounded, see
// groundingError). Provenance is always taken from the chunk; the model is
// allowed to be sloppy there without it counting against the sample.
func acceptSample(rawJSON string, chunk parse.Chunk) (dsl.Paragraph, string, error) {
	var lifted dsl.Paragraph
	if err := unmarshalLiftedParagraph([]byte(rawJSON), &lifted); err != nil {
		return dsl.Paragraph{}, "llm_response_unparseable", err
	}
	if err := groundingError(lifted, chunk.Text); err != nil {
		return dsl.Paragraph{}, "lift_ungrounded", err
	}
	lifted.Hash = chunk.Hash
	lifted.SourceFile = chunk.SourceFile
	lifted.StartLine = chunk.StartLine
	lifted.EndLine = chunk.EndLine
	lifted.Text = chunk.Text
	return lifted, "", nil
}

// sampleOutcome is the result of one sample: an accepted reading (para), a
// request that failed (err), or a reading that was refused (refused, with the
// diagnostic reason to report it under).
type sampleOutcome struct {
	taken   bool
	para    dsl.Paragraph
	err     error
	reason  string
	refused error
}

func (o sampleOutcome) failed() bool { return o.err != nil || o.refused != nil }

// takeSample asks the model for one reading of the paragraph and decides
// whether it can be used. It holds one of the run's request slots for as long
// as it is talking to the model.
func takeSample(ctx context.Context, opts Options, chunk parse.Chunk) sampleOutcome {
	opts.slots.acquire()
	defer opts.slots.release()

	rawJSON, err := liftOnce(ctx, opts, chunk)
	if err != nil {
		return sampleOutcome{taken: true, err: err}
	}
	lifted, reason, verr := acceptSample(rawJSON, chunk)
	if verr == nil {
		return sampleOutcome{taken: true, para: lifted}
	}
	// Bounded retry-with-feedback: if the backend supports repair,
	// re-call it ONCE with the prior raw output and the reason it was
	// refused. If the repaired output is accepted, use it as the
	// sample; any other outcome (no repair capability, repair errored,
	// repair still refused) falls through to the diagnostic. Strictly
	// one extra attempt per sample.
	if rl, ok := opts.LLMClient.(repairLifter); ok {
		repaired, rerr := rl.LiftRepair(ctx, chunk, opts.Vocab, dsl.JSONSchema(), rawJSON, verr.Error())
		if rerr == nil {
			if fixed, _, ferr := acceptSample(repaired, chunk); ferr == nil {
				return sampleOutcome{taken: true, para: fixed}
			}
		}
	}
	return sampleOutcome{taken: true, reason: reason, refused: verr}
}

func sampleAndAgree(ctx context.Context, opts Options, chunk parse.Chunk) (dsl.Paragraph, *Diagnostic, []dsl.Paragraph, error) {
	n := effectiveSampleCount(opts.SampleCount)
	mode := opts.AgreementMode
	if mode == "" {
		mode = AgreementMajority
	}

	// Take the samples, up to opts.Concurrency at a time. Each goes into its
	// own slot; the loop below reads the slots in sample order, so the
	// paragraph's reading does not depend on which request answered first.
	// A sample that ends the paragraph (any failure in strict mode, or the
	// backend refusing outright) stops further samples from being requested.
	outcomes := make([]sampleOutcome, n)
	workers := opts.Concurrency
	if workers < 1 {
		workers = 1
	}
	forEachInOrder(n, workers, func(i int) bool {
		o := takeSample(ctx, opts, chunk)
		outcomes[i] = o
		return o.failed() && (mode == AgreementStrict || IsPermanentBackendError(o.err))
	})

	samples := make([]dsl.Paragraph, 0, n)
	var firstErrDiag *Diagnostic

	for i, o := range outcomes {
		if !o.taken {
			// Only reachable after a sample that ends the paragraph, which
			// the loop returns on before getting here.
			break
		}
		if o.err != nil {
			if IsPermanentBackendError(o.err) {
				// The key or the model is wrong. Every other sample and
				// paragraph would fail the same way, so stop the run.
				return dsl.Paragraph{}, nil, nil, o.err
			}
			diag := &Diagnostic{
				ParagraphHash: chunk.Hash,
				StartLine:     chunk.StartLine,
				EndLine:       chunk.EndLine,
				Reason:        "llm_error",
				Detail:        fmt.Sprintf("sample %d of %d failed: %s", i+1, n, o.err.Error()),
			}
			if mode == AgreementStrict {
				return paragraphShellFor(chunk), diag, samples, nil
			}
			if firstErrDiag == nil {
				firstErrDiag = diag
			}
			continue
		}
		if o.refused != nil {
			diag := &Diagnostic{
				ParagraphHash: chunk.Hash,
				StartLine:     chunk.StartLine,
				EndLine:       chunk.EndLine,
				Reason:        o.reason,
				Detail:        fmt.Sprintf("sample %d of %d: %s", i+1, n, o.refused.Error()),
			}
			if mode == AgreementStrict {
				return paragraphShellFor(chunk), diag, samples, nil
			}
			if firstErrDiag == nil {
				firstErrDiag = diag
			}
			continue
		}
		samples = append(samples, o.para)
	}

	if n == 1 {
		// Gate disabled; pass the single sample through unconditionally.
		if len(samples) > 0 {
			return samples[0], nil, samples, nil
		}
		// SampleCount==1 with the single call failing — surface the
		// recorded error diagnostic.
		return paragraphShellFor(chunk), firstErrDiag, samples, nil
	}

	// Majority mode: tolerate per-sample errors up to floor(n/2). Need
	// at least ceil(n/2) successful samples to form a meaningful
	// agreement check. With those, fall through to the same
	// constraintsAgree check as strict — agreement among the
	// successful subset is still required (this is "tolerate errors,
	// not disagreement among returned values"; the more conservative of
	// the two possible relaxations).
	if mode == AgreementMajority {
		threshold := (n + 1) / 2 // ceil(n/2)
		if len(samples) < threshold {
			detail := fmt.Sprintf("majority requires >=%d of %d successful samples; only %d succeeded", threshold, n, len(samples))
			// Report the paragraph under the reason its first sample was lost:
			// "the model could not be reached" and "the model's reading was
			// refused" call for different responses from the reader.
			reason := "llm_error"
			if firstErrDiag != nil {
				detail = detail + " — " + firstErrDiag.Detail
				reason = firstErrDiag.Reason
			}
			return paragraphShellFor(chunk), &Diagnostic{
				ParagraphHash: chunk.Hash,
				StartLine:     chunk.StartLine,
				EndLine:       chunk.EndLine,
				Reason:        reason,
				Detail:        detail,
			}, samples, nil
		}
	}

	if agree, _ := ConstraintsAgree(samples); !agree {
		// Grade, don't gate: rather than dropping the paragraph, take the
		// plurality whole-set signature among the successful samples and
		// emit its representative, annotated with the agreement ratio so
		// downstream consumers can weigh a contested lift.
		rep, agreed := pluralityGroup(samples)
		rep.Agreement = &dsl.LiftAgreement{
			Agreed:  agreed,
			Samples: n,
			Ratio:   float64(agreed) / float64(n),
		}
		return rep, nil, samples, nil
	}

	// All successful samples agreed; the first is as good as any other.
	rep := samples[0]
	// A sample that failed or was refused did not agree with anything, so the
	// ratio is taken over the samples attempted, not the ones that survived.
	rep.Agreement = &dsl.LiftAgreement{
		Agreed:  len(samples),
		Samples: n,
		Ratio:   float64(len(samples)) / float64(n),
	}
	return rep, nil, samples, nil
}

// pluralityGroup groups the samples by their whole-set canonical signature
// (each sample's constraints sorted by dsl.CanonicalConstraintKey and joined
// into one string) and returns the representative paragraph of the largest
// group together with that group's size. Ties are broken deterministically:
// the winning group is the one whose representative's signature sorts first,
// which (because each member of a group shares the same signature) is a
// stable, input-order-independent choice.
func pluralityGroup(samples []dsl.Paragraph) (dsl.Paragraph, int) {
	type group struct {
		rep   dsl.Paragraph
		count int
	}
	groups := make(map[string]*group)
	for _, s := range samples {
		key := wholeSetSignature(s)
		if g, ok := groups[key]; ok {
			g.count++
		} else {
			groups[key] = &group{rep: s, count: 1}
		}
	}

	// Deterministic selection: iterate signature keys in sorted order and
	// keep the first one that attains the maximum count. Sorting the keys
	// makes the tie-break independent of map iteration order and of the
	// samples' arrival order.
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	bestKey := keys[0]
	for _, k := range keys[1:] {
		if groups[k].count > groups[bestKey].count {
			bestKey = k
		}
	}
	return groups[bestKey].rep, groups[bestKey].count
}

// WholeSetSignature is the EXPORTED reuse seam over wholeSetSignature: the
// ambiguity prober (internal/ambiguity) clusters retained samples by this exact
// signature so the prober and the agreement gate's plurality grouping
// (pluralityGroup) never disagree about what "the same reading" means. It is a
// thin pass-through — the canonicalisation logic stays in one place — so a
// consumer outside the package can compute the SAME cluster key without
// reimplementing dsl.CanonicalConstraintKey ordering. Two paragraphs share a
// signature iff ConstraintsAgree would consider them equal.
func WholeSetSignature(p dsl.Paragraph) string {
	return wholeSetSignature(p)
}

// DisagreementAxis names the FIRST axis on which two readings of the same
// paragraph differ, reusing the exact same per-axis walk disagreementSummary
// uses (sameKind → sameActor → sameAction → sameWhen → sameTiming →
// sameExcludes). It is the EXPORTED labeling seam for the ambiguity prober:
// given two qualifying clusters' representative paragraphs (a, b), it returns a
// short label ("kind"|"actor"|"action"|"guard"|"timing"|"excludes"|"value")
// describing which axis the readings diverge on, for the question text only —
// the cluster identity itself is WholeSetSignature, not this axis. "guard" is
// the human label for the When antecedent; "value" is the fallback when the
// constraint counts differ or no single field localises the divergence.
//
// It does NOT define a reading (WholeSetSignature subsumes every axis); it only
// labels the dispersion the signatures already established, mirroring the
// design's "tell the author WHICH axis the readings disagree on".
func DisagreementAxis(a, b dsl.Paragraph) string {
	ca := canonicaliseConstraints(a.Constraints)
	cb := canonicaliseConstraints(b.Constraints)
	if len(ca) != len(cb) {
		return "value"
	}
	canon := [][]dsl.Constraint{ca, cb}
	for ci := 0; ci < len(ca); ci++ {
		switch {
		case !sameKind(canon, ci):
			return "kind"
		case !sameActor(canon, ci):
			return "actor"
		case !sameAction(canon, ci):
			return "action"
		case !sameWhen(canon, ci):
			return "guard"
		case !sameTiming(canon, ci):
			return "timing"
		case !sameExcludes(canon, ci):
			return "excludes"
		}
	}
	return "value"
}

// wholeSetSignature returns a single string capturing a paragraph's entire
// constraint set, canonicalised so that constraint order and meaningless ID
// drift do not affect the signature. Two paragraphs share a signature iff
// ConstraintsAgree would consider them equal.
func wholeSetSignature(p dsl.Paragraph) string {
	canon := canonicaliseConstraints(p.Constraints)
	keys := make([]string, len(canon))
	for i, c := range canon {
		keys[i] = dsl.CanonicalConstraintKey(c)
	}
	return strings.Join(keys, "\n")
}

// effectiveSampleCount clamps the configured SampleCount to legal values.
// 0 → use DefaultSampleCount; ≥1 → use as-is; negative is treated as
// "use default" to be forgiving of typo'd CLI input.
func effectiveSampleCount(configured int) int {
	if configured <= 0 {
		return DefaultSampleCount
	}
	return configured
}

// ConstraintsAgree returns true iff every sample carries the same
// canonicalised constraint set. On disagreement it returns a short
// human-readable summary citing the first axis that failed.
//
// Exported so callers outside the gate can apply the same canonical
// agreement check instead of duplicating the canonicalisation logic.
func ConstraintsAgree(samples []dsl.Paragraph) (bool, string) {
	if len(samples) < 2 {
		return true, ""
	}
	canon0 := canonicaliseConstraints(samples[0].Constraints)
	for i := 1; i < len(samples); i++ {
		canon := canonicaliseConstraints(samples[i].Constraints)
		if !reflect.DeepEqual(canon0, canon) {
			return false, disagreementSummary(samples)
		}
	}
	return true, ""
}

// CanonicaliseConstraints is the EXPORTED reuse seam over canonicaliseConstraints:
// the ambiguity prober renders a reading's canonical constraint set (IDs zeroed,
// sorted by dsl.CanonicalConstraintKey) into the question WITHOUT reimplementing
// the canonicalisation. Thin pass-through so the one canonical projection serves
// the gate and the prober identically.
func CanonicaliseConstraints(cs []dsl.Constraint) []dsl.Constraint {
	return canonicaliseConstraints(cs)
}

// canonicaliseConstraints returns a copy of cs with each constraint's ID
// zeroed (the ID is paragraph-hash:index and varies meaninglessly across
// samples) and the slice sorted by dsl.CanonicalConstraintKey. This makes
// constraint order across samples not count as disagreement.
func canonicaliseConstraints(cs []dsl.Constraint) []dsl.Constraint {
	out := make([]dsl.Constraint, len(cs))
	copy(out, cs)
	for i := range out {
		out[i].ID = ""
	}
	sort.SliceStable(out, func(i, j int) bool {
		return dsl.CanonicalConstraintKey(out[i]) < dsl.CanonicalConstraintKey(out[j])
	})
	return out
}

// disagreementSummary describes the first axis on which the samples
// differ, citing the actual values to make the diagnostic useful for
// debugging the prompt or the upstream LLM.
func disagreementSummary(samples []dsl.Paragraph) string {
	counts := make([]int, len(samples))
	for i, s := range samples {
		counts[i] = len(s.Constraints)
	}
	if !allInts(counts, counts[0]) {
		return fmt.Sprintf("constraint count differed across samples: %v", counts)
	}

	// Constraint counts agree, so the disagreement is in field values.
	// Walk constraint-by-constraint (using canonical sort) and report
	// the first field that differs.
	canon := make([][]dsl.Constraint, len(samples))
	for i, s := range samples {
		canon[i] = canonicaliseConstraints(s.Constraints)
	}
	for ci := 0; ci < len(canon[0]); ci++ {
		if !sameKind(canon, ci) {
			return summariseField("kind", canon, ci, func(c dsl.Constraint) string { return string(c.Kind) })
		}
		if !sameActor(canon, ci) {
			return summariseField("actor", canon, ci, func(c dsl.Constraint) string { return c.Actor })
		}
		if !sameAction(canon, ci) {
			return summariseField("action", canon, ci, func(c dsl.Constraint) string { return c.Action })
		}
		if !sameWhen(canon, ci) {
			return summariseField("when", canon, ci, func(c dsl.Constraint) string {
				if c.When == nil {
					return "<nil>"
				}
				return fmt.Sprintf("%s %s %s", c.When.Variable, c.When.Op, c.When.Value)
			})
		}
		if !sameTiming(canon, ci) {
			return summariseField("timing", canon, ci, func(c dsl.Constraint) string {
				if c.Timing == nil {
					return "<nil>"
				}
				return renderTiming(*c.Timing)
			})
		}
		if !sameExcludes(canon, ci) {
			return summariseField("excludes", canon, ci, func(c dsl.Constraint) string {
				return strings.Join(c.Excludes, ",")
			})
		}
	}
	return "samples differ but the disagreement axis could not be localised"
}

func allInts(xs []int, want int) bool {
	for _, x := range xs {
		if x != want {
			return false
		}
	}
	return true
}

func sameKind(canon [][]dsl.Constraint, ci int) bool {
	first := canon[0][ci].Kind
	for _, cs := range canon[1:] {
		if cs[ci].Kind != first {
			return false
		}
	}
	return true
}

func sameActor(canon [][]dsl.Constraint, ci int) bool {
	first := canon[0][ci].Actor
	for _, cs := range canon[1:] {
		if cs[ci].Actor != first {
			return false
		}
	}
	return true
}

func sameAction(canon [][]dsl.Constraint, ci int) bool {
	first := canon[0][ci].Action
	for _, cs := range canon[1:] {
		if cs[ci].Action != first {
			return false
		}
	}
	return true
}

func sameWhen(canon [][]dsl.Constraint, ci int) bool {
	first := canon[0][ci].When
	for _, cs := range canon[1:] {
		if !reflect.DeepEqual(first, cs[ci].When) {
			return false
		}
	}
	return true
}

func sameTiming(canon [][]dsl.Constraint, ci int) bool {
	first := canon[0][ci].Timing
	for _, cs := range canon[1:] {
		if !reflect.DeepEqual(first, cs[ci].Timing) {
			return false
		}
	}
	return true
}

func sameExcludes(canon [][]dsl.Constraint, ci int) bool {
	first := append([]string(nil), canon[0][ci].Excludes...)
	sort.Strings(first)
	for _, cs := range canon[1:] {
		other := append([]string(nil), cs[ci].Excludes...)
		sort.Strings(other)
		if !reflect.DeepEqual(first, other) {
			return false
		}
	}
	return true
}

// renderTiming returns a terse, integer-valued human-readable view of a
// Timing for use inside diagnostic detail strings. MinSec and MaxSec
// are dereferenced when non-nil; printed as "nil" when nil. Replaces a
// previous fmt.Sprintf("%+v", t) call site that leaked Go pointer
// addresses (e.g. "Max:0x4b25...") into the diagnostic output.
func renderTiming(t dsl.Timing) string {
	min := "nil"
	if t.MinSec != nil {
		min = fmt.Sprintf("%d", *t.MinSec)
	}
	max := "nil"
	if t.MaxSec != nil {
		max = fmt.Sprintf("%d", *t.MaxSec)
	}
	return fmt.Sprintf("Bound:%s Min:%s Max:%s Trigger:%s", t.Bound, min, max, t.Trigger)
}

func summariseField(field string, canon [][]dsl.Constraint, ci int, render func(dsl.Constraint) string) string {
	values := make([]string, len(canon))
	for i, cs := range canon {
		values[i] = fmt.Sprintf("%q", render(cs[ci]))
	}
	return fmt.Sprintf("constraint %d %s disagreed across samples: %s", ci, field, strings.Join(values, ", "))
}
