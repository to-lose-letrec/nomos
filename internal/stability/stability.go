// Package stability turns a non-deterministic lift (N samples per paragraph)
// into stability-graded defects by resampling. Given several candidate
// constraint-sets per source paragraph, Resample assembles many whole-document
// variants by picking one sample per paragraph, runs an injected detector on
// each, and tallies which defects survive across the variants. A defect that
// survives every variant is robust to lift noise; one that appears only for a
// particular sample choice is fragile, and its confidence is downgraded
// accordingly via defect.TierForStability.
//
// The detector is injected (the `detect` parameter) precisely so this package
// stays a light leaf: it depends only on internal/dsl and internal/defect plus
// the standard library. It MUST NOT import internal/solve or internal/lower —
// the caller wires those into the detect closure.
package stability

import (
	"math/rand"
	"sort"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// Resample assembles `rounds` whole-document variants and tallies defect
// survival across them.
//
// For each round it builds a []dsl.Paragraph in `order` by picking one sample
// per hash from samplesByHash. A SINGLE seeded generator drives the whole run
// (one rand.New(rand.NewSource(seed)) created once, then samples[r.Intn(n)] per
// paragraph per round), so the full sequence — and therefore the output — is
// reproducible for a given (samplesByHash, order, rounds, seed). A hash with
// exactly one sample always picks that sample. A hash listed in `order` but
// absent or empty in samplesByHash contributes no paragraph (it is skipped),
// keeping the generator-draw count tied to the populated hashes only.
//
// detect(paragraphs) is called once per round. Distinct defects are tallied
// across rounds keyed by (Kind, sorted set of ParagraphHashes). survival =
// appearances / rounds. The representative instance is the one from the first
// round the key appeared in; it is stamped with Confidence =
// defect.TierForStability(Kind, survival) and AgreementRatio = survival, then
// returned. Survival lives in exactly one place: each returned Defect's
// AgreementRatio. Returning []defect.Defect makes Resample a drop-in for the
// single-pass detect result.
//
// rounds <= 0 returns nil.
func Resample(
	samplesByHash map[string][]dsl.Paragraph,
	order []string,
	rounds int,
	seed int64,
	detect func([]dsl.Paragraph) []defect.Defect,
) []defect.Defect {
	if rounds <= 0 {
		return nil
	}

	r := rand.New(rand.NewSource(seed))

	type tally struct {
		rep         defect.Defect
		appearances int
		firstRound  int
		keyOrder    int // emission order = first-appearance order, for stable output
	}
	tallies := map[string]*tally{}
	var keyOrder []string

	for round := 0; round < rounds; round++ {
		paragraphs := make([]dsl.Paragraph, 0, len(order))
		for _, h := range order {
			samples := samplesByHash[h]
			if len(samples) == 0 {
				continue // hash absent/empty: contributes no paragraph
			}
			paragraphs = append(paragraphs, samples[r.Intn(len(samples))])
		}

		defects := detect(paragraphs)

		// A defect may legitimately appear more than once within a single
		// round (e.g. two findings that share kind and hash set are unusual
		// but not impossible); count each key at most once per round so
		// survival stays a true per-round appearance fraction.
		seenThisRound := map[string]bool{}
		for _, d := range defects {
			key := defectKey(d)
			if seenThisRound[key] {
				continue
			}
			seenThisRound[key] = true

			t, ok := tallies[key]
			if !ok {
				t = &tally{rep: d, firstRound: round, keyOrder: len(keyOrder)}
				tallies[key] = t
				keyOrder = append(keyOrder, key)
			}
			t.appearances++
		}
	}

	out := make([]defect.Defect, 0, len(keyOrder))
	for _, key := range keyOrder {
		t := tallies[key]
		survival := float64(t.appearances) / float64(rounds)
		d := t.rep
		d.Confidence = defect.TierForStability(d.Kind, survival)
		d.AgreementRatio = survival
		out = append(out, d)
	}
	return out
}

// defectKey renders a defect's identity as "<kind>\x00<sorted hashes>". Two
// defects are the same finding iff their kind and source-paragraph-hash set
// match, mirroring the (kind, line/hash set) keying cmd/nomos uses for OOD
// defect comparison. ParagraphHashes is copied before sorting so the caller's
// slice is not mutated.
func defectKey(d defect.Defect) string {
	hashes := append([]string(nil), d.ParagraphHashes...)
	sort.Strings(hashes)
	return string(d.Kind) + "\x00" + strings.Join(hashes, ",")
}
