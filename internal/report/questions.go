package report

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/actionidentity"
	"github.com/to-lose-letrec/nomos/internal/ambiguity"
	"github.com/to-lose-letrec/nomos/internal/completeness"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interpret"
)

// JSONQuestion is the rendered per-question entry in the schema-v1 envelope: the
// interpretation-question channel. It expands the transport-free
// interpret.Question with the SourceSpans the report layer recovers from the
// document — for the question's OWN paragraph AND for each would-yield partner —
// exactly as RenderJSONDefect derives a defect's spans. The spans are display
// provenance only; the load-bearing identity stays on the hashes/ids.
//
// Questions are ADDITIVE and SEPARATE from defects: they name a would-be conflict
// the system cannot ASSERT (the plain "if" is the precise lift) and asks the author
// to adjudicate. A questions[] entry NEVER implies a defect — Result.Defects and
// paragraphs[] are byte-identical whether or not the prober ran (the 0-FP invariant).
type JSONQuestion struct {
	Class            string      `json:"class"`
	ParagraphHash    string      `json:"paragraph_hash"`
	ConstraintID     string      `json:"constraint_id"`
	Text             string      `json:"text"`
	Rewrite          JSONRewrite `json:"rewrite"`
	WouldYieldHashes []string    `json:"would_yield_hashes"`
	// SourceSpans locate the question's paragraph AND each would-yield partner in
	// source, derived here from the document (like JSONDefect.SourceSpans). The
	// question paragraph sorts first by file/line; partners follow in span order.
	SourceSpans []SourceSpan `json:"source_spans"`

	// The fields below render the LOCKED escalation contract shape.
	// They are ADDITIVE — the fields above
	// stay for back-compat. Both the interpret path (buildJSONQuestions) and the
	// action-identity path (RenderActionIdentityQuestions) populate them through
	// the SAME shared helpers, so a consumer sees one shape regardless of producer.
	//
	// ID is content-addressed and STABLE: a short hex prefix of
	// hash(kind + sorted side anchors + condition). Same spec ⇒ same id, so an
	// offline answer survives re-runs (the load-bearing CI property).
	ID      string           `json:"id"`
	Kind    string           `json:"kind"`
	Sides   []QuestionSide   `json:"sides"`
	Options []QuestionOption `json:"options"`
}

// QuestionSide is one constraint involved in a surfaced ambiguity, with the
// display span the report layer recovers from the document. It generalises the
// flat ParagraphHash/ConstraintID (+ would-yield partners) into a symmetric list.
type QuestionSide struct {
	ParagraphHash string     `json:"paragraph_hash"`
	ConstraintID  string     `json:"constraint_id"`
	Action        string     `json:"action"`
	SourceSpan    SourceSpan `json:"source_span"`
	// Line is the side's source paragraph text, recovered from the document by
	// ParagraphHash. It is the adjudication-time preview's display of the prose the
	// side stands for. Empty when the paragraph is not found.
	Line string `json:"line"`
}

// QuestionOption is one adjudication a Question offers, carrying its consequence
// and the machine resolution move it maps to. The option ids are the fixed,
// generalisable vocabulary confirm / distinguish / reword (LOCKED contract).
type QuestionOption struct {
	ID          string             `json:"id"`
	Label       string             `json:"label"`
	Consequence string             `json:"consequence"`
	Resolution  QuestionResolution `json:"resolution"`
	// Preview is the adjudication-time preview of the edits this option would apply.
	// It is set
	// only for the "confirm" option of an action-identity question, and only when the
	// caller threads a non-empty preview for that question; nil (omitted) otherwise.
	Preview *OptionPreview `json:"preview,omitempty"`
}

// LabeledChange is one edit in an adjudication-time preview: a labeled,
// file/line-located before→after hunk with its change kind. AfterRendered marks
// whether After is the rendered (prose) form. The report layer does NOT compute
// these — they are threaded in from the caller (the repair layer), so report
// carries no dependency on internal/repair.
type LabeledChange struct {
	Label         string `json:"label"`
	File          string `json:"file"`
	StartLine     int    `json:"start_line"`
	EndLine       int    `json:"end_line"`
	ChangeKind    string `json:"change_kind"`
	Before        string `json:"before"`
	After         string `json:"after"`
	AfterRendered bool   `json:"after_rendered"`
}

// OptionPreview is the set of LabeledChanges an option would apply, shown at
// adjudication time so the author sees the consequence before choosing.
type OptionPreview struct {
	Changes []LabeledChange `json:"changes"`
}

// QuestionResolution is the machine move an option maps to: answer / affirm /
// dismiss / revise (the existing-or-trivial apply moves).
type QuestionResolution struct {
	Move string `json:"move"`
}

// JSONRewrite is the rendered drafted edit a Question carries (set only_if on the
// named constraint). It mirrors interpret.Rewrite 1:1.
type JSONRewrite struct {
	Kind         string `json:"kind"`
	ConstraintID string `json:"constraint_id"`
}

// buildJSONQuestions renders the interpretation questions into envelope shape,
// recovering SourceSpans for each question's paragraph and would-yield partners
// from doc. The order matches interpret.Probe's deterministic order. It is the ONE
// place a Question is rendered, so every transport that calls report.JSON emits an
// identical questions[] by construction.
func buildJSONQuestions(questions []interpret.Question, doc dsl.Document) []JSONQuestion {
	out := make([]JSONQuestion, 0, len(questions))
	spanFor := spanRecoverer(doc)

	for _, q := range questions {
		entry := JSONQuestion{
			Class:            q.Class,
			ParagraphHash:    q.ParagraphHash,
			ConstraintID:     q.ConstraintID,
			Text:             q.Text,
			Rewrite:          JSONRewrite{Kind: q.Rewrite.Kind, ConstraintID: q.Rewrite.ConstraintID},
			WouldYieldHashes: append([]string(nil), q.WouldYieldHashes...),
		}

		// Spans: the question paragraph first, then each distinct would-yield
		// partner. Dedup by hash so a partner that equals the question paragraph (it
		// never does — partnersOf excludes own — but be robust) is listed once.
		seen := map[string]bool{}
		if s, ok := spanFor(q.ParagraphHash); ok {
			seen[q.ParagraphHash] = true
			entry.SourceSpans = append(entry.SourceSpans, s)
		}
		partnerSpans := make([]SourceSpan, 0, len(q.WouldYieldHashes))
		for _, h := range q.WouldYieldHashes {
			if seen[h] {
				continue
			}
			seen[h] = true
			if s, ok := spanFor(h); ok {
				partnerSpans = append(partnerSpans, s)
			}
		}
		sort.Slice(partnerSpans, func(i, j int) bool {
			if partnerSpans[i].File != partnerSpans[j].File {
				return partnerSpans[i].File < partnerSpans[j].File
			}
			return partnerSpans[i].StartLine < partnerSpans[j].StartLine
		})
		entry.SourceSpans = append(entry.SourceSpans, partnerSpans...)

		// LOCKED escalation-contract fields. Kind is the interpretation channel;
		// the sides are this constraint plus each would-yield partner; the options
		// are the fixed confirm/distinguish/reword vocabulary (answer/dismiss/revise
		// for interpret_only_if). The id is the stable content-addressed hash.
		entry.Kind = "interpret_only_if"
		sides := []QuestionSide{}
		if s, ok := spanFor(q.ParagraphHash); ok {
			sides = append(sides, QuestionSide{ParagraphHash: q.ParagraphHash, ConstraintID: q.ConstraintID, SourceSpan: s})
		} else {
			sides = append(sides, QuestionSide{ParagraphHash: q.ParagraphHash, ConstraintID: q.ConstraintID})
		}
		partnerSides := partnerSidesFor(q.ParagraphHash, q.WouldYieldHashes, spanFor)
		entry.Sides = append(sides, partnerSides...)
		entry.Options = []QuestionOption{
			{ID: "confirm", Label: "Yes — only-if (this is a conflict)", Consequence: "contradiction at the would-yield spans", Resolution: QuestionResolution{Move: "answer"}},
			{ID: "distinguish", Label: "No — plain conditional", Consequence: "no conflict", Resolution: QuestionResolution{Move: "dismiss"}},
			{ID: "reword", Label: "Reword the requirement", Consequence: "you edit, re-check", Resolution: QuestionResolution{Move: "revise"}},
		}
		entry.ID = stableQuestionID(entry.Kind, sideAnchors(entry.Sides), q.Class)

		out = append(out, entry)
	}
	return out
}

// spanRecoverer returns a closure mapping a paragraph hash to its display
// SourceSpan, recovered from doc exactly as JSONDefect.SourceSpans are. It is the
// SHARED span-recovery used by every question renderer so spans are derived one
// way across the interpret and action-identity channels.
func spanRecoverer(doc dsl.Document) func(string) (SourceSpan, bool) {
	paraByHash := make(map[string]dsl.Paragraph, len(doc.Paragraphs))
	for _, p := range doc.Paragraphs {
		paraByHash[p.Hash] = p
	}
	return func(h string) (SourceSpan, bool) {
		p, ok := paraByHash[h]
		if !ok {
			return SourceSpan{}, false
		}
		file := p.SourceFile
		if file == "" {
			file = doc.SourceFile
		}
		return SourceSpan{File: file, StartLine: p.StartLine, EndLine: p.EndLine}, true
	}
}

// partnerSidesFor builds the QuestionSide list for an interpret question's
// would-yield partners (deduped against own hash and each other, span-ordered),
// mirroring buildJSONQuestions' partner-span recovery. The partners carry no
// constraint id (the interpret channel names only the OWN constraint).
func partnerSidesFor(ownHash string, partners []string, spanFor func(string) (SourceSpan, bool)) []QuestionSide {
	seen := map[string]bool{ownHash: true}
	out := make([]QuestionSide, 0, len(partners))
	for _, h := range partners {
		if seen[h] {
			continue
		}
		seen[h] = true
		s, _ := spanFor(h)
		out = append(out, QuestionSide{ParagraphHash: h, SourceSpan: s})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SourceSpan.File != out[j].SourceSpan.File {
			return out[i].SourceSpan.File < out[j].SourceSpan.File
		}
		return out[i].SourceSpan.StartLine < out[j].SourceSpan.StartLine
	})
	return out
}

// sideAnchors collects each side's (paragraph_hash, constraint_id) anchor for the
// stable-ID hash. Order-independence is the caller-via-stableQuestionID concern
// (it sorts), so this just projects the anchors in side order.
func sideAnchors(sides []QuestionSide) []string {
	anchors := make([]string, 0, len(sides))
	for _, s := range sides {
		anchors = append(anchors, s.ParagraphHash+"\x00"+s.ConstraintID)
	}
	return anchors
}

// stableQuestionID is the content-addressed, stable question id used by BOTH
// renderers (the load-bearing CI property: same spec ⇒ same id, so an offline
// answer survives re-runs). It hashes kind + the SORTED side anchors
// (paragraph_hash+constraint_id) + any condition with sha256, returning a short
// hex prefix behind a "q_" tag. Sorting the anchors makes the id symmetric in the
// sides, matching actionidentity.pairKey's order-independence.
func stableQuestionID(kind string, anchors []string, condition string) string {
	sorted := append([]string(nil), anchors...)
	sort.Strings(sorted)
	h := sha256.New()
	h.Write([]byte(kind))
	h.Write([]byte("\x01"))
	h.Write([]byte(strings.Join(sorted, "\x02")))
	h.Write([]byte("\x01"))
	h.Write([]byte(condition))
	return "q_" + hex.EncodeToString(h.Sum(nil))[:16]
}

// RenderJSONQuestions renders the interpretation questions into the envelope's
// JSONQuestion shape, recovering each question's SourceSpans from doc. It is the
// exported wrapper over buildJSONQuestions (the ONE assembly path) so a consumer
// that emits a SEPARATE response shape carrying questions — the cmd-layer triage
// JSON — renders each question IDENTICALLY to the schema-v1 envelope, the same
// way RenderJSONDefect is exported for the defect channel. Keeping one rendering
// across surfaces without coupling them to the envelope wrapper.
func RenderJSONQuestions(questions []interpret.Question, doc dsl.Document) []JSONQuestion {
	return buildJSONQuestions(questions, doc)
}

// RenderActionIdentityQuestions renders the action-identity near-misses
// (actionidentity.Probe) into the SAME JSONQuestion shape buildJSONQuestions
// produces, so both producers surface one contract. Each near-miss becomes a Kind="action_identity" question over its
// two opposing sides, recovering each side's SourceSpan from doc through the
// SHARED spanRecoverer, with the fixed confirm/distinguish/reword options mapping
// to affirm/dismiss/revise. The id uses the SAME stableQuestionID hash, so an
// offline answer survives re-runs identically to the interpret channel.
func RenderActionIdentityQuestions(qs []actionidentity.Question, doc dsl.Document, confirmPreviews [][]LabeledChange) []JSONQuestion {
	out := make([]JSONQuestion, 0, len(qs))
	spanFor := spanRecoverer(doc)
	// Paragraph text lookup for each side's Line — the adjudication-time preview's
	// prose display, recovered by ParagraphHash like spanRecoverer recovers spans.
	textByHash := make(map[string]string, len(doc.Paragraphs))
	for _, p := range doc.Paragraphs {
		textByHash[p.Hash] = p.Text
	}

	for i, q := range qs {
		sides := make([]QuestionSide, 0, len(q.Sides))
		for _, s := range q.Sides {
			span, _ := spanFor(s.ParagraphHash)
			sides = append(sides, QuestionSide{
				ParagraphHash: s.ParagraphHash,
				ConstraintID:  s.ConstraintID,
				Action:        s.Action,
				SourceSpan:    span,
				Line:          textByHash[s.ParagraphHash],
			})
		}

		text := fmt.Sprintf(
			"Lines %s and %s conflict IF %q and %q are the same act. Are they?",
			lineLabel(sides, 0), lineLabel(sides, 1),
			actionAt(q.Sides, 0), actionAt(q.Sides, 1),
		)

		entry := JSONQuestion{
			Class: "action_identity",
			Text:  text,
			Kind:  "action_identity",
			Sides: sides,
			Options: []QuestionOption{
				{ID: "confirm", Label: "Yes — same act", Consequence: "contradiction at both sides", Resolution: QuestionResolution{Move: "affirm"}},
				{ID: "distinguish", Label: "No — distinct acts", Consequence: "no conflict", Resolution: QuestionResolution{Move: "dismiss"}},
				{ID: "reword", Label: "Reword one requirement", Consequence: "you edit, re-check", Resolution: QuestionResolution{Move: "revise"}},
			},
		}
		// Adjudication-time preview: attach the threaded confirm-preview to the
		// "confirm" option only (distinguish/reword carry none). Robust to a nil or
		// short confirmPreviews, and skip an empty per-question slice. The "confirm"
		// option is index 0 by the fixed vocabulary above.
		if i < len(confirmPreviews) && len(confirmPreviews[i]) > 0 {
			entry.Options[0].Preview = &OptionPreview{Changes: confirmPreviews[i]}
		}
		// SourceSpans mirror the interpret channel's display provenance: each
		// side's span in side order (already deterministic from Probe).
		for _, s := range sides {
			entry.SourceSpans = append(entry.SourceSpans, s.SourceSpan)
		}
		// Condition is the unified canonical act — the proposition the question
		// turns on — so two distinct near-misses over the same sides stay distinct.
		entry.ID = stableQuestionID(entry.Kind, sideAnchors(sides), q.UnifiedAction)

		out = append(out, entry)
	}
	return out
}

// RenderAmbiguityQuestions renders the general-ambiguity-via-sampling questions
// (ambiguity.Probe) into the SAME JSONQuestion shape buildJSONQuestions produces,
// so all three producers surface one locked contract. Each dispersing paragraph
// becomes a Kind="ambiguity" question with one side per qualifying Reading; every
// side shares the paragraph's ParagraphHash and recovers the SAME SourceSpan/Line
// from doc through the SHARED spanRecoverer. The reading's STRUCTURE is rendered
// into the side's Action field (the same field action_identity uses for a per-side
// surface), so the author sees "reading A: <structure>" vs "reading B:
// <structure>".
//
// The fixed confirm/distinguish/reword vocabulary IDs are unchanged from the
// locked contract; only the labels/consequences specialize. Note the
// divergent resolution moves: confirm → "affirm" but ADVISORY (the CLI
// resolveQuestions clears it without materializing any defect — a chosen reading
// is one consistent structure, not a contradiction), distinguish → "dismiss"
// (the author asserts the prose is unambiguous), reword → "revise".
//
// The id uses the SAME stableQuestionID hash with the paragraph hash as the
// condition: because all sides carry the same ParagraphHash and readings are not
// single constraints, each side's ConstraintID is set to the reading's Signature
// so sideAnchors yields hash\x00<signature> anchors — stable AND distinct per
// question. Same spec ⇒ same samples ⇒ same signatures ⇒ same id (the CI property).
func RenderAmbiguityQuestions(qs []ambiguity.Question, doc dsl.Document) []JSONQuestion {
	out := make([]JSONQuestion, 0, len(qs))
	spanFor := spanRecoverer(doc)
	textByHash := make(map[string]string, len(doc.Paragraphs))
	for _, p := range doc.Paragraphs {
		textByHash[p.Hash] = p.Text
	}

	for _, q := range qs {
		span, _ := spanFor(q.ParagraphHash)
		sides := make([]QuestionSide, 0, len(q.Readings))
		for _, r := range q.Readings {
			sides = append(sides, QuestionSide{
				ParagraphHash: q.ParagraphHash,
				ConstraintID:  r.Signature,
				Action:        renderReading(r),
				SourceSpan:    span,
				Line:          textByHash[q.ParagraphHash],
			})
		}

		text := fmt.Sprintf(
			"Paragraph %s is ambiguous: its %d lift samples disperse into %d stable readings that disagree on the %s. Which reading is intended?",
			shortHashPrefix(q.ParagraphHash), q.SampleCount, len(q.Readings), q.DisagreeAxis,
		)

		entry := JSONQuestion{
			Class:         "ambiguity",
			ParagraphHash: q.ParagraphHash,
			Text:          text,
			Kind:          "ambiguity",
			Sides:         sides,
			Options: []QuestionOption{
				{ID: "confirm", Label: "Pick a reading", Consequence: "adopt one structure (advisory)", Resolution: QuestionResolution{Move: "affirm"}},
				{ID: "distinguish", Label: "No — unambiguous", Consequence: "no question", Resolution: QuestionResolution{Move: "dismiss"}},
				{ID: "reword", Label: "Reword the requirement", Consequence: "you edit, re-check", Resolution: QuestionResolution{Move: "revise"}},
			},
		}
		for _, s := range sides {
			entry.SourceSpans = append(entry.SourceSpans, s.SourceSpan)
		}
		// The question turns on ONE paragraph (not a unified act), so the
		// condition is the paragraph hash; the per-reading Signature anchors keep
		// distinct questions over the same paragraph distinct.
		entry.ID = stableQuestionID(entry.Kind, sideAnchors(sides), q.ParagraphHash)

		out = append(out, entry)
	}
	return out
}

// RenderCompletenessQuestions renders the completeness coverage-gap questions
// (completeness.Probe) into the SAME JSONQuestion shape buildJSONQuestions
// produces, so all FOUR producers surface one locked contract.
//
// Each gap becomes a Kind="completeness" question with one side per COVERED case
// (its governing constraint id + recovered span/line; Action = "X == <value>")
// then ONE side for the UNCOVERED value (no constraint id; Action = "X ==
// <value>"; span recovered from the value's first-mention paragraph). Each side
// recovers its SourceSpan/Line from doc through the SHARED spanRecoverer.
//
// The fixed confirm/distinguish/reword vocabulary IDs are unchanged from the
// locked contract; only the labels/consequences specialize. Note the divergent
// resolution moves: confirm → "affirm" but ADVISORY (the CLI
// resolveQuestions clears it materializing NOTHING — an uncovered value is a
// missing rule, not a clash z3 can prove), distinguish → "dismiss" (the author
// asserts X is exhaustive as covered), reword → "revise".
//
// The id uses the SAME stableQuestionID hash with the condition set to
// VariableCanonical + "\x00" + UncoveredValue, so two distinct uncovered values
// on the same variable stay distinct questions and the same spec ⇒ same canonical
// values ⇒ same id (the CI property). The uncovered side carries no constraint id,
// so its anchor is hash\x00 — stable; the covered sides' anchors plus the
// condition make the id distinct per question.
func RenderCompletenessQuestions(qs []completeness.Question, doc dsl.Document) []JSONQuestion {
	out := make([]JSONQuestion, 0, len(qs))
	spanFor := spanRecoverer(doc)
	textByHash := make(map[string]string, len(doc.Paragraphs))
	for _, p := range doc.Paragraphs {
		textByHash[p.Hash] = p.Text
	}

	for _, q := range qs {
		sides := make([]QuestionSide, 0, len(q.Sides))
		covered := make([]string, 0, len(q.Sides))
		for _, s := range q.Sides {
			span, _ := spanFor(s.ParagraphHash)
			sides = append(sides, QuestionSide{
				ParagraphHash: s.ParagraphHash,
				ConstraintID:  s.ConstraintID,
				Action:        q.VariableCanonical + " == " + s.Value,
				SourceSpan:    span,
				Line:          textByHash[s.ParagraphHash],
			})
			if s.Governed {
				covered = append(covered, s.Value)
			}
		}

		text := fmt.Sprintf(
			"requirements govern %s∈{%s}; %s == %s is referenced but ungoverned — is that a gap?",
			q.VariableCanonical, strings.Join(covered, ", "), q.VariableCanonical, q.UncoveredValue,
		)

		entry := JSONQuestion{
			Class:         "completeness",
			ParagraphHash: q.Sides[len(q.Sides)-1].ParagraphHash,
			Text:          text,
			Kind:          "completeness",
			Sides:         sides,
			Options: []QuestionOption{
				{ID: "confirm", Label: "Yes — that is a gap", Consequence: "advisory (no defect materialized)", Resolution: QuestionResolution{Move: "affirm"}},
				{ID: "distinguish", Label: "Not a gap — exhaustive as covered", Consequence: "no question", Resolution: QuestionResolution{Move: "dismiss"}},
				{ID: "reword", Label: "Reword the requirement", Consequence: "you edit, re-check", Resolution: QuestionResolution{Move: "revise"}},
			},
		}
		for _, s := range sides {
			entry.SourceSpans = append(entry.SourceSpans, s.SourceSpan)
		}
		entry.ID = stableQuestionID(entry.Kind, sideAnchors(sides), q.VariableCanonical+"\x00"+q.UncoveredValue)

		out = append(out, entry)
	}
	return out
}

// renderReading renders one ambiguity Reading's canonical constraint set into a
// compact, deterministic surface for the side's Action field, so the author sees
// the structure each reading implies. It reuses dsl.Pretty (the same
// prose-rendering the rest of the report uses) per constraint, joined by "; ".
func renderReading(r Reading) string {
	if len(r.Constraints) == 0 {
		return "(no constraints)"
	}
	parts := make([]string, 0, len(r.Constraints))
	for _, c := range r.Constraints {
		parts = append(parts, dsl.Pretty(c))
	}
	return strings.Join(parts, "; ")
}

// Reading is the report-layer alias for ambiguity.Reading so renderReading's
// signature does not leak the prober package into every call site; it is the
// same value the prober produces.
type Reading = ambiguity.Reading

// shortHashPrefix renders a stable, short prefix of a content hash for human
// text (the full hash stays on ParagraphHash). Display-only.
func shortHashPrefix(h string) string {
	if len(h) > 8 {
		return h[:8]
	}
	return h
}

// lineLabel renders the human "Lines A and B" fragment for side i from its
// recovered span (start line, or the paragraph hash prefix when the span is
// unknown), keeping the text deterministic.
func lineLabel(sides []QuestionSide, i int) string {
	if i >= len(sides) {
		return "?"
	}
	s := sides[i]
	if s.SourceSpan.StartLine > 0 {
		return fmt.Sprintf("%d", s.SourceSpan.StartLine)
	}
	if len(s.ParagraphHash) >= 8 {
		return s.ParagraphHash[:8]
	}
	return s.ParagraphHash
}

// actionAt returns the un-unified action surface for side i (the wording each
// side actually states), used in the action-identity question text.
func actionAt(sides [2]actionidentity.Side, i int) string {
	return sides[i].Action
}

// TextQuestions writes the human-readable "questions:" section to w when the prober
// produced any. Each question is rendered with its source spans (recovered via
// buildJSONQuestions, the SAME assembly the JSON envelope uses, so text and JSON
// never disagree). It is TEXT-PRESENTATION ONLY: questions are a separate channel
// and never influence exit codes. Empty questions → zero bytes (output is unchanged
// when --interpret is off or found nothing), mirroring report.Text.
func TextQuestions(w io.Writer, questions []interpret.Question, doc dsl.Document) error {
	if len(questions) == 0 {
		return nil
	}
	rendered := buildJSONQuestions(questions, doc)
	if _, err := io.WriteString(w, "\nquestions:\n"); err != nil {
		return err
	}
	for _, q := range rendered {
		var loc string
		if len(q.SourceSpans) > 0 {
			s := q.SourceSpans[0]
			loc = fmt.Sprintf("%s:%d-%d", s.File, s.StartLine, s.EndLine)
		}
		if _, err := fmt.Fprintf(w, "  - [%s] %s: %s\n", q.Class, loc, q.Text); err != nil {
			return err
		}
	}
	return nil
}
