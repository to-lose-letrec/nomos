package main

import (
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/repair"
	"github.com/to-lose-letrec/nomos/internal/report"
)

// TestDefectIDMatchesRepairIdentity fences the deliberate duplication between
// report.DefectID (in the report layer, kept free of an internal/repair
// dependency) and repair.IdentityOf. The /apply round-trip MATCHES a move's
// defect_id (rendered by report.DefectID via RenderJSONDefect) against the
// defect repair.Enumerate re-derives (keyed by repair.IdentityOf). If the two
// string formats ever drift, defect-citation matching breaks SILENTLY with no
// compile-time guard — so pin byte-equality here.
func TestDefectIDMatchesRepairIdentity(t *testing.T) {
	cases := []defect.Defect{
		{Kind: defect.KindContradiction, ParagraphHashes: []string{"h1", "h2"}},
		{Kind: defect.KindContradiction, ParagraphHashes: []string{"h2", "h1"}}, // order-independent
		{Kind: defect.KindGap, ParagraphHashes: []string{"p9"}},
		{Kind: defect.KindContradiction, ParagraphHashes: nil}, // the !anyResolved synthetic fallback
	}
	for _, d := range cases {
		if got, want := report.DefectID(d), repair.IdentityOf(d); got != want {
			t.Fatalf("DefectID/IdentityOf drift for %+v: report.DefectID=%q repair.IdentityOf=%q", d, got, want)
		}
	}
}
