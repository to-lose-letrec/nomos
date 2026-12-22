package corpusgen

// score.go measures Nomos's OWN detection against the corpus's planted gold,
// with NO LLM in the loop. For each Spec it lowers and solves the gold DSL
// directly, classifies the result with internal/defect, then matches the
// detector's predicted defects against the Spec's Expected GoldDefects.
//
// The match key is (kind, sorted set of source start-lines) — byte-for-byte
// the same granularity cmd/nomos/ood_test.go keys on (its defectKey:
// "kind@l1,l2,..."). A predicted defect that matches a gold is a true
// positive (TP); an unmatched gold is a false negative (FN); an unmatched
// predicted is a false positive (FP). A CLEAN spec carries no gold, so any
// defect the detector emits on it is necessarily an FP.
//
// Recovering a predicted defect's source start-lines mirrors
// internal/report.JSONReport exactly: each defect.Defect carries
// ParagraphHashes, and each hash resolves through the document's paragraphs
// to that paragraph's StartLine. The gold's GoldDefect.SourceSpans carry the
// same StartLines (Generate stamps both from the line-layout contract), so
// equal line-sets line up.
//
// Detection is reused wholesale — lower.Lower, solve.Check, defect.Classify.
// score.go never reimplements any of it.

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// KindCounts holds the confusion-matrix tallies for one defect kind (or the
// overall total). Precision and Recall are derived; see their methods.
type KindCounts struct {
	TP int // predicted defect matched a planted gold
	FP int // predicted defect matched no gold (includes any defect on a clean spec)
	FN int // planted gold matched no predicted defect
}

// add folds another KindCounts into the receiver.
func (c *KindCounts) add(o KindCounts) {
	c.TP += o.TP
	c.FP += o.FP
	c.FN += o.FN
}

// Precision is TP / (TP + FP). A kind with no predictions (TP+FP == 0) has no
// precision to report and returns 1.0 by convention (nothing wrong was said).
func (c KindCounts) Precision() float64 {
	denom := c.TP + c.FP
	if denom == 0 {
		return 1.0
	}
	return float64(c.TP) / float64(denom)
}

// Recall is TP / (TP + FN). A kind with no gold (TP+FN == 0) has no recall to
// report and returns 1.0 by convention (nothing was missed).
func (c KindCounts) Recall() float64 {
	denom := c.TP + c.FN
	if denom == 0 {
		return 1.0
	}
	return float64(c.TP) / float64(denom)
}

// ScoreReport is the aggregate result of scoring a corpus. Overall is the
// sum across all kinds; ByKind holds the same confusion matrix split by
// defect kind (the corpusgen Kind* constants minus "clean", which never
// carries gold). Unscored counts specs skipped because the solver was
// unavailable; SkippedZ3 records whether that happened at all.
type ScoreReport struct {
	Overall   KindCounts
	ByKind    map[string]KindCounts
	Specs     int  // specs actually scored (solver ran)
	Unscored  int  // specs skipped because solve.Check returned ErrZ3NotFound
	SkippedZ3 bool // true if any spec was left unscored for that reason
}

// Score runs Nomos's real detection over each Spec's gold DSL and tallies the
// predicted defects against the planted gold. z3Binary is passed through to
// solve.Options.Binary ("" uses the default `z3` lookup).
//
// If solve.Check reports ErrZ3NotFound, the offending spec is left UNSCORED
// (counted in Unscored, SkippedZ3 set) rather than crashing — the caller
// decides whether an all-unscored report is acceptable. Any other solver
// error is also treated as unscored for that spec, since a detection that
// could not run must not masquerade as a clean (FP-free) result.
func Score(specs []Spec, z3Binary string) ScoreReport {
	rep := ScoreReport{ByKind: map[string]KindCounts{}}
	ctx := context.Background()

	for _, spec := range specs {
		// Pipeline parity: apply the shipped post-lift/pre-lower normalization
		// (single-document actor defaulting) before lowering,
		// exactly as cmd/nomos/processFile does, so the deterministic proof
		// reflects the real detection path. NormalizeActors is a pure copy and
		// preserves paragraph hashes + start-lines, so the gold/predicted
		// line-set keys line up unchanged.
		doc := canon.NormalizeActors(spec.Doc)
		script := lower.Lower(doc.Paragraphs)
		res, err := solve.Check(ctx, script, solve.Options{Binary: z3Binary})
		if err != nil {
			rep.Unscored++
			if errors.Is(err, solve.ErrZ3NotFound) {
				rep.SkippedZ3 = true
			}
			continue
		}
		predicted := defect.Classify(doc, res, script)
		rep.Specs++

		per := scoreSpec(spec, predicted)
		for kind, c := range per {
			agg := rep.ByKind[kind]
			agg.add(c)
			rep.ByKind[kind] = agg
			rep.Overall.add(c)
		}
	}
	return rep
}

// scoreSpec matches one spec's predicted defects against its gold and returns
// the per-kind confusion counts contributed by this spec. Matching is by the
// (kind, sorted start-line set) key, compared as a multiset so two distinct
// same-key defects are tallied by count (mirroring ood_test.go's keyCounts).
func scoreSpec(spec Spec, predicted []defect.Defect) map[string]KindCounts {
	startLineByHash := startLineIndex(spec.Doc)

	goldKeys := map[string]int{}
	goldKind := map[string]string{}
	for _, g := range spec.Expected {
		k := goldDefectKey(g)
		goldKeys[k]++
		goldKind[k] = g.Kind
	}

	predKeys := map[string]int{}
	predKind := map[string]string{}
	for _, d := range predicted {
		k := predictedDefectKey(d, startLineByHash)
		predKeys[k]++
		predKind[k] = string(d.Kind)
	}

	out := map[string]KindCounts{}
	bump := func(kind string, f func(*KindCounts)) {
		c := out[kind]
		f(&c)
		out[kind] = c
	}

	// True positives and false negatives: walk the gold multiset.
	for k, want := range goldKeys {
		got := predKeys[k]
		tp := got
		if want < tp {
			tp = want
		}
		kind := goldKind[k]
		if tp > 0 {
			bump(kind, func(c *KindCounts) { c.TP += tp })
		}
		if want > tp {
			bump(kind, func(c *KindCounts) { c.FN += want - tp })
		}
	}
	// False positives: predicted keys in excess of gold.
	for k, got := range predKeys {
		want := goldKeys[k]
		if got > want {
			bump(predKind[k], func(c *KindCounts) { c.FP += got - want })
		}
	}
	return out
}

// startLineIndex maps each paragraph hash to its 1-based StartLine, exactly as
// internal/report.JSONReport recovers source spans from ParagraphHashes.
func startLineIndex(doc dsl.Document) map[string]int {
	out := make(map[string]int, len(doc.Paragraphs))
	for _, p := range doc.Paragraphs {
		out[p.Hash] = p.StartLine
	}
	return out
}

// predictedDefectKey renders a predicted Defect as "kind@l1,l2,..." by
// resolving its ParagraphHashes to source start-lines through the document.
// A hash with no matching paragraph is skipped (it contributes no line),
// matching JSONReport's behaviour. This is the predicted-side analogue of
// ood_test.go's defectKey.
func predictedDefectKey(d defect.Defect, startLineByHash map[string]int) string {
	lines := make([]int, 0, len(d.ParagraphHashes))
	seen := map[int]bool{}
	for _, h := range d.ParagraphHashes {
		line, ok := startLineByHash[h]
		if !ok || seen[line] {
			continue
		}
		seen[line] = true
		lines = append(lines, line)
	}
	return keyFromLines(string(d.Kind), lines)
}

// goldDefectKey renders a GoldDefect as "kind@l1,l2,..." from its planted
// SourceSpans' start lines — the gold-side analogue of ood_test.go's
// defectKey.
func goldDefectKey(g GoldDefect) string {
	lines := make([]int, 0, len(g.SourceSpans))
	seen := map[int]bool{}
	for _, s := range g.SourceSpans {
		if seen[s.StartLine] {
			continue
		}
		seen[s.StartLine] = true
		lines = append(lines, s.StartLine)
	}
	return keyFromLines(g.Kind, lines)
}

// keyFromLines builds the "kind@l1,l2,..." key from a kind and a (possibly
// unsorted) line set, sorting the lines so the key is order-insensitive —
// identical in form to ood_test.go's defectKey.
func keyFromLines(kind string, lines []int) string {
	sort.Ints(lines)
	parts := make([]string, len(lines))
	for i, l := range lines {
		parts[i] = strconv.Itoa(l)
	}
	return kind + "@" + strings.Join(parts, ",")
}

// String renders the report as a fixed-width table: overall first, then each
// kind in stable (alphabetical) order, followed by the z3-availability note.
func (r ScoreReport) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "scored %d spec(s)", r.Specs)
	if r.Unscored > 0 {
		fmt.Fprintf(&b, ", %d unscored", r.Unscored)
		if r.SkippedZ3 {
			b.WriteString(" (z3 unavailable)")
		}
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "%-14s %4s %4s %4s %9s %9s\n", "kind", "TP", "FP", "FN", "precision", "recall")
	writeRow(&b, "overall", r.Overall)
	kinds := make([]string, 0, len(r.ByKind))
	for k := range r.ByKind {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		writeRow(&b, k, r.ByKind[k])
	}
	return b.String()
}

func writeRow(b *strings.Builder, label string, c KindCounts) {
	fmt.Fprintf(b, "%-14s %4d %4d %4d %9.3f %9.3f\n",
		label, c.TP, c.FP, c.FN, c.Precision(), c.Recall())
}
