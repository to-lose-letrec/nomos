// Package report renders defect lists in two equally first-class formats:
// human-readable prose with file:line citations, and a stable JSON
// envelope for machine consumers. Both backends are first-class
// because Nomos is intended to be consumed by other LLM-driven tools as
// well as humans; a prose-only surface would force downstream
// re-parsing.
package report

import (
	"encoding/json"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/to-lose-letrec/nomos/internal/actionidentity"
	"github.com/to-lose-letrec/nomos/internal/ambiguity"
	"github.com/to-lose-letrec/nomos/internal/completeness"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interpret"
)

// JSONSchemaVersion is stamped into every JSON envelope. Bump it on any
// backwards-incompatible change to the envelope shape so machine consumers
// can fail fast on unrecognised versions.
//
// CONVENTION: a purely ADDITIVE, ALWAYS-PRESENT top-level field (a new key
// that is emitted on every envelope, empty/zeroed on a clean run, so a
// consumer never has to branch on its presence) stays "v1". Existing
// consumers ignore an unknown key; the contract they already read is
// unchanged. diagnostics, coverage_loss, and paragraphs were all added this
// way — three additive-in-v1 fields, no bump. questions is the FOURTH such field:
// always-present, []-nil-guarded, empty on a run without the prober.
// z3_present and all_decided are the FIFTH and SIXTH: always-present booleans
// (a bool key always marshals), carrying the run's solver-availability and
// all-checks-decided signals into the envelope. Only a backwards-INCOMPATIBLE
// change (renaming/removing a key, changing a type or its meaning) bumps the
// version.
const JSONSchemaVersion = "v1"

// SourceSpan locates a defect citation in a single file.
type SourceSpan struct {
	File      string `json:"file"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

// JSONDefect is the per-defect entry inside the envelope. It expands a
// defect.Defect with the source spans recovered from the document and the
// lifted DSL fragments for each participating constraint.
type JSONDefect struct {
	Kind          string           `json:"kind"`
	ParagraphHash []string         `json:"paragraph_hashes"`
	ConstraintIDs []string         `json:"constraint_ids"`
	SourceSpans   []SourceSpan     `json:"source_spans"`
	LiftedDSL     []dsl.Constraint `json:"lifted_dsl"`
	Explanation   string           `json:"explanation"`
	// DefectID is the defect's stable identity — kind + the sorted set of its
	// source-paragraph hashes — the SAME key repair.IdentityOf / the scorer use to
	// match a defect across re-solves. It is ADDITIVE in v1 (always present): the
	// agent-loop /apply move cites it so the server can re-derive the verified repair
	// menu and re-locate the exact defect after a re-check. It never implies a defect changed shape — two runs over the same prose +
	// same kind yield the same DefectID by construction.
	DefectID string `json:"defect_id"`
	// Confidence is the defect's tier ("high"/"medium"/"low") and
	// AgreementRatio is the MIN lift-agreement ratio over its source
	// paragraphs. Both are additive: omitempty keeps the envelope
	// shape backwards-compatible for consumers (and fixtures) that predate
	// confidence scoring.
	Confidence     string  `json:"confidence,omitempty"`
	AgreementRatio float64 `json:"agreement_ratio,omitempty"`
	// Conflation flags a defect as possibly conflating two distinct issues
	// (e.g. a confident-but-wrong lift presenting as a clean contradiction),
	// and ConflationReason is a short human-readable rationale. Both are
	// additive: omitempty keeps the envelope shape backwards-compatible
	// for consumers (and fixtures) that predate conflation flagging. The
	// field is SEPARATE from Confidence — a defect can be high-confidence and
	// conflation-suspected at once.
	Conflation       string `json:"conflation,omitempty"`
	ConflationReason string `json:"conflation_reason,omitempty"`
}

// JSONDiagnostic is a per-paragraph diagnostic-family entry: the signals
// that tell a machine consumer the result may be PARTIAL. These reach JSON
// parity with what a human already sees on stderr (drops that feed exit 4,
// plus advisory lift-incomplete notices that did not drop the paragraph).
//
// Advisory distinguishes lift_incomplete (paragraph WAS lifted; not in
// coverage accounting) from genuine drops (needs_classification,
// confidence_gate_*), so a consumer can weight them correctly.
type JSONDiagnostic struct {
	Reason        string `json:"reason"`
	SourceFile    string `json:"source_file,omitempty"`
	StartLine     int    `json:"start_line"`
	EndLine       int    `json:"end_line"`
	Detail        string `json:"detail,omitempty"`
	ParagraphHash string `json:"paragraph_hash,omitempty"`
	Advisory      bool   `json:"advisory"`
}

// JSONCoverageLoss is the coverage-loss summary the cmd layer already
// computes for the stderr line and exit-4 gate. Carrying it in the envelope
// means a JSON consumer no longer needs to read exit codes to learn the run
// dropped a high fraction of paragraphs.
type JSONCoverageLoss struct {
	TotalParagraphs int     `json:"total_paragraphs"`
	DistinctDropped int     `json:"distinct_dropped"`
	Threshold       float64 `json:"threshold"`
	High            bool    `json:"high"`
}

// JSONEnvelope wraps the defect list with metadata machine consumers need
// to interpret it. Diagnostics, CoverageLoss, and Paragraphs are ALWAYS
// present (empty array / zeroed summary on a clean run) so consumers needn't
// branch on presence — they are additive in v1.
type JSONEnvelope struct {
	SchemaVersion string           `json:"schema_version"`
	GeneratedAt   string           `json:"generated_at"`
	Defects       []JSONDefect     `json:"defects"`
	Diagnostics   []JSONDiagnostic `json:"diagnostics"`
	CoverageLoss  JSONCoverageLoss `json:"coverage_loss"`
	// Paragraphs is the three-verdict roster — one entry per paragraph
	// OCCURRENCE in document order, each tagged checked / defective /
	// unverifiable. It is the tool's honesty surface: the tool proves
	// what it checked and NAMES what it could not see. ALWAYS present (a
	// non-nil empty slice on an empty doc), additive in v1.
	Paragraphs []JSONParagraph `json:"paragraphs"`
	// Questions is the interpretation-question channel: would-be
	// conflicts the system cannot ASSERT (the plain "if" is the precise lift) and
	// asks the author to adjudicate. ALWAYS present (a non-nil empty slice when the
	// prober is off or found nothing), additive in v1 — the FOURTH such field. A
	// questions[] entry NEVER implies a defect: Defects and Paragraphs are
	// byte-identical whether or not the prober ran (the 0-FP invariant).
	Questions []JSONQuestion `json:"questions"`
	// Z3Present reports whether the z3 solver binary was available to THIS run.
	// A z3-absent run performed no contradiction checking, so a consumer must
	// not read an empty defects[] as "consistent" when this is false. ALWAYS
	// present (a bool always marshals), additive in v1 — the FIFTH such field.
	Z3Present bool `json:"z3_present"`
	// AllDecided mirrors check.Result.AllDecided: every solver check over the
	// final lifted document returned a definitive verdict. False when z3 was
	// absent or any check came back undecided — so a 0-defect envelope with
	// all_decided:false is an UNDER-DECIDED result, never a certification. For
	// a multi-file CLI run it is the AND across the per-file results. ALWAYS
	// present, additive in v1 — the SIXTH such field. Data-plumbing only: no
	// exit code or verdict is gated on it here.
	AllDecided bool `json:"all_decided"`
}

// JSON writes the envelope to w. The output is pretty-printed (2-space
// indent) and ends with a trailing newline. Both human eyes and machine
// parsers handle this; if a future caller wants compact output, add a
// flag rather than a second function.
func JSON(w io.Writer, defects []defect.Defect, doc dsl.Document, now func() time.Time, diagnostics []JSONDiagnostic, coverageLoss JSONCoverageLoss, questions []interpret.Question, actionIdentityQuestions []actionidentity.Question, actionIdentityConfirmPreviews [][]LabeledChange, ambiguityQuestions []ambiguity.Question, completenessQuestions []completeness.Question, z3Present bool, allDecided bool) error {
	if now == nil {
		now = time.Now
	}
	// Diagnostics is ALWAYS present in the envelope: a non-nil empty slice
	// marshals as [] (not null) so a clean run carries an explicit "no
	// partiality" signal rather than an absent key.
	if diagnostics == nil {
		diagnostics = []JSONDiagnostic{}
	}
	env := JSONEnvelope{
		SchemaVersion: JSONSchemaVersion,
		GeneratedAt:   now().UTC().Format(time.RFC3339),
		Defects:       buildJSONDefects(defects, doc),
		Diagnostics:   diagnostics,
		CoverageLoss:  coverageLoss,
		// Assemble the three-verdict roster HERE — report.JSON is the ONE
		// seam. It already
		// holds the roster (doc.Paragraphs), the defective set (defects), and
		// the drop family (diagnostics); buildJSONParagraphs derives the
		// verdicts from exactly those, so every transport that calls report.JSON
		// (CLI, HTTP, MCP) emits an identical paragraphs[] by construction.
		Paragraphs: buildJSONParagraphs(doc, defects, diagnostics),
		// questions[] is ALWAYS present (the FOURTH additive-in-v1 field): a non-nil
		// empty slice marshals as [] (not null) when the prober is off or found
		// nothing, so a consumer never branches on presence. buildJSONQuestions
		// recovers each question's source spans from doc here — the ONE seam, so CLI,
		// HTTP, and MCP emit an identical questions[] by construction. The
		// action-identity near-misses, general-ambiguity dispersions, and
		// completeness coverage-gaps are SIBLING producers rendered into the SAME
		// contract shape (RenderActionIdentityQuestions / RenderAmbiguityQuestions /
		// RenderCompletenessQuestions) and APPENDED here, so the questions[] channel
		// carries ALL FOUR kinds. When a prober is off (or
		// found nothing), its slice is empty and questions[] is unchanged
		// — the additive-in-v1 invariant (with --ambiguity off, ambiguityQuestions is
		// empty so the appended ambiguity slice is empty).
		Questions: append(append(append(buildJSONQuestions(questions, doc), RenderActionIdentityQuestions(actionIdentityQuestions, doc, actionIdentityConfirmPreviews)...), RenderAmbiguityQuestions(ambiguityQuestions, doc)...), RenderCompletenessQuestions(completenessQuestions, doc)...),
		// z3_present / all_decided are threaded from the caller (the CLI's
		// solve.Available() + merged AllDecided; serve/MCP's per-request solver
		// lookup + check.Result.AllDecided) through this ONE seam, so every
		// transport emits them by construction — never hand-assembled per
		// transport. Data-plumbing only: nothing here gates on them.
		Z3Present:  z3Present,
		AllDecided: allDecided,
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(env)
}

// buildJSONDefects threads defects through the document to recover source
// spans and lifted-DSL fragments. The order matches defect.Classify's
// stable order. It is a thin loop over RenderJSONDefect so the per-defect
// shape is rendered in exactly ONE place — shared verbatim by the schema-v1
// envelope here and the /repairs response (which renders each defect with
// RenderJSONDefect so the two surfaces never diverge).
func buildJSONDefects(defects []defect.Defect, doc dsl.Document) []JSONDefect {
	out := make([]JSONDefect, 0, len(defects))
	for _, d := range defects {
		out = append(out, RenderJSONDefect(d, doc))
	}
	return out
}

// DefectID renders a defect's stable identity: its Kind, then its source-paragraph
// hashes SORTED, NUL-joined. It is BYTE-IDENTICAL to repair.identityOf /
// interpret.identityOf (the verifier's D-gone key) — duplicated here, not imported,
// so the report layer carries no dependency on internal/repair. The agent-loop
// /apply move cites this value so the server can re-locate the exact defect after a
// re-check.
func DefectID(d defect.Defect) string {
	hashes := append([]string(nil), d.ParagraphHashes...)
	sort.Strings(hashes)
	return string(d.Kind) + "\x00" + strings.Join(hashes, "\x00")
}

// RenderJSONDefect renders ONE defect.Defect into the JSONDefect shape used
// inside the schema-v1 envelope: kind, paragraph hashes, constraint ids, the
// source spans recovered from doc, the lifted DSL fragments, the explanation,
// and the confidence/conflation stamps. It is exported so consumers that emit
// a SEPARATE response shape carrying defects (the repair menu's /repairs and
// MCP `repair` surfaces) render each defect IDENTICALLY to the envelope —
// keeping one defect contract across transports without coupling those
// surfaces to the envelope wrapper.
func RenderJSONDefect(d defect.Defect, doc dsl.Document) JSONDefect {
	entry := JSONDefect{
		Kind:             string(d.Kind),
		ParagraphHash:    append([]string(nil), d.ParagraphHashes...),
		ConstraintIDs:    append([]string(nil), d.ConstraintIDs...),
		Explanation:      d.Explanation,
		DefectID:         DefectID(d),
		Confidence:       string(d.Confidence),
		AgreementRatio:   d.AgreementRatio,
		Conflation:       string(d.Conflation),
		ConflationReason: d.ConflationReason,
	}
	paraByHash := make(map[string]dsl.Paragraph, len(doc.Paragraphs))
	for _, p := range doc.Paragraphs {
		paraByHash[p.Hash] = p
	}
	// Source spans: derived from owning paragraphs, sorted by file then by
	// start line for stable output.
	seen := map[string]bool{}
	for _, h := range d.ParagraphHashes {
		p, ok := paraByHash[h]
		if !ok {
			continue
		}
		if seen[p.Hash] {
			continue
		}
		seen[p.Hash] = true
		file := p.SourceFile
		if file == "" {
			file = doc.SourceFile
		}
		entry.SourceSpans = append(entry.SourceSpans, SourceSpan{
			File:      file,
			StartLine: p.StartLine,
			EndLine:   p.EndLine,
		})
	}
	sort.Slice(entry.SourceSpans, func(i, j int) bool {
		if entry.SourceSpans[i].File != entry.SourceSpans[j].File {
			return entry.SourceSpans[i].File < entry.SourceSpans[j].File
		}
		return entry.SourceSpans[i].StartLine < entry.SourceSpans[j].StartLine
	})
	// Lifted DSL: include the constraint structs for inline audit.
	constraintByID := make(map[string]dsl.Constraint)
	for _, p := range doc.Paragraphs {
		for _, c := range p.Constraints {
			constraintByID[c.ID] = c
		}
	}
	for _, id := range d.ConstraintIDs {
		if c, ok := constraintByID[id]; ok {
			entry.LiftedDSL = append(entry.LiftedDSL, c)
		}
	}
	return entry
}
