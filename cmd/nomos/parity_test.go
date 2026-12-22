package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
	"github.com/to-lose-letrec/nomos/internal/report"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// seedStubsFromContentSome is the partial-seed analogue of seedStubsFromContent:
// it parses the in-memory spec bytes and writes a stub fixture ONLY for
// paragraphs whose trimmed text appears in the stubs map (a nil/empty Constraints
// entry writes a shell paragraph, which lifts as under-lifted, not dropped).
// Paragraphs absent from the map get NO fixture, so the stub client returns
// ErrStubMiss → an llm_error drop. This is the byte-based sibling of
// seedStubsForSomeParagraphs, used because the server reads content from the
// request body, not from disk.
func seedStubsFromContentSome(t *testing.T, sourceFile string, content []byte, stubDir string, stubs map[string]liftFixture) {
	t.Helper()
	chunks, err := parse.Paragraphs(sourceFile, content)
	if err != nil {
		t.Fatalf("parse content: %v", err)
	}
	for _, c := range chunks {
		fixture, ok := stubs[trimText(c.Text)]
		if !ok {
			continue
		}
		para := dsl.Paragraph{
			Hash:      c.Hash,
			StartLine: c.StartLine,
			EndLine:   c.EndLine,
			Text:      c.Text,
		}
		for i, cons := range fixture.Constraints {
			cons.ID = c.Hash + ":" + itoa(i)
			para.Constraints = append(para.Constraints, cons)
		}
		bs, err := json.Marshal(para)
		if err != nil {
			t.Fatalf("marshal stub: %v", err)
		}
		if err := os.WriteFile(filepath.Join(stubDir, c.Hash+".json"), bs, 0o644); err != nil {
			t.Fatalf("write stub: %v", err)
		}
	}
}

// CLI<->SERVER ENVELOPE PARITY
// ============================
//
// The load-bearing property of the service layer:
// internal/check.Check is the single shared core, and BOTH transports — the CLI's
// `nomos check --format=json` and the server's POST /check — render the SAME
// schema-v1 JSON envelope (report.JSON) from one Check result. "One contract, two
// transports."
//
// These tests prove that property end-to-end: for the SAME spec content + SAME
// options + SAME stub fixtures, the two envelopes are EQUIVALENT — same defects
// (kind + source-line sets + confidence), same diagnostics (reason/span/advisory),
// same coverage_loss (total/distinct/threshold/high), same schema_version. The
// only field allowed to differ is the volatile generated_at timestamp, which is
// normalized away before comparison.
//
// If any field diverges, that is a real service-layer defect (the two transports
// would no longer be one contract), and the test fails NAMING the field and both
// values.

// runCLICheckJSON writes spec content to a file under dir at the given base name
// and runs the CLI `check --format=json` over it with the supplied option flags,
// a fresh cache, and the shared stubDir. It returns the parsed envelope and the
// exit code. Using the same on-disk path the server is told to cite via
// source_file keeps the two transports' citations comparable.
func runCLICheckJSON(t *testing.T, specPath, stubDir string, extraFlags ...string) (report.JSONEnvelope, int) {
	t.Helper()
	args := []string{
		"check", "--format=json",
		"--cache-dir=" + t.TempDir(),
		"--stub-dir=" + stubDir,
	}
	args = append(args, extraFlags...)
	args = append(args, specPath)

	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	var env report.JSONEnvelope
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("CLI stdout not a valid envelope: %v\nexit=%d\nstdout: %s\nstderr: %s", err, code, stdout.String(), stderr.String())
	}
	return env, code
}

// postCheckEnvelopeDirect POSTs the spec content to the httptest server with the
// SAME source_file the CLI cited (so diagnostics/source_spans file names line up)
// and the SAME options, and returns the parsed envelope plus the HTTP status.
func postCheckEnvelopeDirect(t *testing.T, ts *httptest.Server, content, sourceFile string, options map[string]json.RawMessage) (report.JSONEnvelope, int) {
	t.Helper()
	body, err := json.Marshal(checkRequest{Content: content, SourceFile: sourceFile, Options: options})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	status, raw := postCheck(t, ts, string(body))
	var env report.JSONEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("server response not a valid envelope: %v\nstatus=%d\nbody: %s", err, status, raw)
	}
	return env, status
}

// normalizeEnvelope blanks the volatile generated_at timestamp so two envelopes
// produced at different instants compare equal on every load-bearing field. It
// returns a copy; the input is not mutated.
func normalizeEnvelope(e report.JSONEnvelope) report.JSONEnvelope {
	e.GeneratedAt = ""
	return e
}

// assertEnvelopesEqual is the parity oracle. It normalizes both envelopes
// (timestamp blanked) and asserts field-by-field equivalence, failing with the
// SPECIFIC diverging field and both values — the "fail_task naming the field"
// contract. A bare reflect.DeepEqual would only say "they differ"; this walks the
// envelope so a regression points straight at the broken field.
func assertEnvelopesEqual(t *testing.T, cli, srv report.JSONEnvelope) {
	t.Helper()
	cli = normalizeEnvelope(cli)
	srv = normalizeEnvelope(srv)

	if cli.SchemaVersion != srv.SchemaVersion {
		t.Errorf("PARITY BREAK [schema_version]: cli=%q server=%q", cli.SchemaVersion, srv.SchemaVersion)
	}

	// coverage_loss: every field is load-bearing (total/distinct/threshold/high).
	if cli.CoverageLoss != srv.CoverageLoss {
		c, s := cli.CoverageLoss, srv.CoverageLoss
		if c.TotalParagraphs != s.TotalParagraphs {
			t.Errorf("PARITY BREAK [coverage_loss.total_paragraphs]: cli=%d server=%d", c.TotalParagraphs, s.TotalParagraphs)
		}
		if c.DistinctDropped != s.DistinctDropped {
			t.Errorf("PARITY BREAK [coverage_loss.distinct_dropped]: cli=%d server=%d", c.DistinctDropped, s.DistinctDropped)
		}
		if c.Threshold != s.Threshold {
			t.Errorf("PARITY BREAK [coverage_loss.threshold]: cli=%v server=%v", c.Threshold, s.Threshold)
		}
		if c.High != s.High {
			t.Errorf("PARITY BREAK [coverage_loss.high]: cli=%v server=%v", c.High, s.High)
		}
	}

	// diagnostics: compare as order-independent sets keyed on the full family
	// shape (reason/source_file/span/advisory/detail). Both channels build the
	// diagnostics slice from the SAME Result.Drops in the SAME order, but a set
	// comparison is the robust oracle (it does not falsely fail on an ordering
	// nuance while still catching any missing/extra/changed entry).
	assertDiagnosticsEqual(t, cli.Diagnostics, srv.Diagnostics)

	// defects: compare as order-independent sets keyed on the parity-relevant
	// fields — kind + source-line sets + confidence — plus the
	// constraint/paragraph identity so a span or DSL divergence is also caught.
	assertDefectsEqual(t, cli.Defects, srv.Defects)

	// paragraphs: the three-verdict roster is ORDER-SENSITIVE (it is emitted in
	// document order, and the dup-hash contract lists every occurrence), so unlike
	// the defect/diagnostic sets above this is an index-by-index comparison.
	assertParagraphsEqual(t, cli.Paragraphs, srv.Paragraphs)

	// questions: the interpretation-question channel. Compared as an
	// order-independent multiset (like defects/diagnostics). On a run without
	// --interpret both are empty, so this holds trivially for every existing parity
	// test too — pinning that the FOURTH additive field stays in lockstep across
	// transports.
	assertQuestionsEqual(t, cli.Questions, srv.Questions)

	// z3_present / all_decided: the FIFTH and SIXTH additive fields. Both sides
	// run in the same environment against the same content, so the solver
	// availability and the decided-ness of the solve must agree — a divergence
	// means one transport hand-assembled the pair instead of threading it
	// through the report.JSON seam.
	if cli.Z3Present != srv.Z3Present {
		t.Errorf("PARITY BREAK [z3_present]: cli=%v server=%v", cli.Z3Present, srv.Z3Present)
	}
	if cli.AllDecided != srv.AllDecided {
		t.Errorf("PARITY BREAK [all_decided]: cli=%v server=%v", cli.AllDecided, srv.AllDecided)
	}
}

// assertParagraphsEqual is the paragraphs[] arm of the parity oracle. The roster
// is order-sensitive (document order, every occurrence listed), so it compares
// index-by-index on EVERY load-bearing field — hash, source_file, line span,
// verdict, reason, detail, advisory — failing with the SPECIFIC index and field
// that diverged. A divergence here means the three transports no longer emit one
// paragraphs[] contract, which is the key deliverable.
func assertParagraphsEqual(t *testing.T, cli, srv []report.JSONParagraph) {
	t.Helper()
	if len(cli) != len(srv) {
		t.Errorf("PARITY BREAK [paragraphs length]: cli=%d server=%d\ncli=%v\nserver=%v",
			len(cli), len(srv), paragraphKeys(cli), paragraphKeys(srv))
		return
	}
	for i := range cli {
		c, s := cli[i], srv[i]
		if c.ParagraphHash != s.ParagraphHash {
			t.Errorf("PARITY BREAK [paragraphs[%d].paragraph_hash]: cli=%q server=%q", i, c.ParagraphHash, s.ParagraphHash)
		}
		if c.SourceFile != s.SourceFile {
			t.Errorf("PARITY BREAK [paragraphs[%d].source_file]: cli=%q server=%q", i, c.SourceFile, s.SourceFile)
		}
		if c.StartLine != s.StartLine || c.EndLine != s.EndLine {
			t.Errorf("PARITY BREAK [paragraphs[%d].lines]: cli=%d-%d server=%d-%d", i, c.StartLine, c.EndLine, s.StartLine, s.EndLine)
		}
		if c.Verdict != s.Verdict {
			t.Errorf("PARITY BREAK [paragraphs[%d].verdict]: cli=%q server=%q", i, c.Verdict, s.Verdict)
		}
		if c.Reason != s.Reason {
			t.Errorf("PARITY BREAK [paragraphs[%d].reason]: cli=%q server=%q", i, c.Reason, s.Reason)
		}
		if c.Detail != s.Detail {
			t.Errorf("PARITY BREAK [paragraphs[%d].detail]: cli=%q server=%q", i, c.Detail, s.Detail)
		}
		if c.Advisory != s.Advisory {
			t.Errorf("PARITY BREAK [paragraphs[%d].advisory]: cli=%q server=%q", i, c.Advisory, s.Advisory)
		}
	}
}

func paragraphKeys(ps []report.JSONParagraph) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, fmt.Sprintf("%s@%d-%d=%s", p.ParagraphHash, p.StartLine, p.EndLine, p.Verdict))
	}
	return out
}

func diagKey(d report.JSONDiagnostic) string {
	return fmt.Sprintf("reason=%s|file=%s|%d-%d|advisory=%v|detail=%s",
		d.Reason, d.SourceFile, d.StartLine, d.EndLine, d.Advisory, d.Detail)
}

func assertDiagnosticsEqual(t *testing.T, cli, srv []report.JSONDiagnostic) {
	t.Helper()
	if len(cli) != len(srv) {
		t.Errorf("PARITY BREAK [diagnostics length]: cli=%d server=%d\ncli=%v\nserver=%v",
			len(cli), len(srv), diagKeys(cli), diagKeys(srv))
	}
	cliSet := map[string]int{}
	for _, d := range cli {
		cliSet[diagKey(d)]++
	}
	srvSet := map[string]int{}
	for _, d := range srv {
		srvSet[diagKey(d)]++
	}
	for k, n := range cliSet {
		if srvSet[k] != n {
			t.Errorf("PARITY BREAK [diagnostics]: entry present %d× in CLI, %d× on server: %s", n, srvSet[k], k)
		}
	}
	for k, n := range srvSet {
		if cliSet[k] != n {
			t.Errorf("PARITY BREAK [diagnostics]: entry present %d× on server, %d× in CLI: %s", n, cliSet[k], k)
		}
	}
}

func diagKeys(ds []report.JSONDiagnostic) []string {
	out := make([]string, 0, len(ds))
	for _, d := range ds {
		out = append(out, diagKey(d))
	}
	sort.Strings(out)
	return out
}

// parityDefectKey renders a defect's parity-relevant identity: kind, confidence, the
// source-line SPAN set (file:start-end, sorted), the constraint-id set, the
// paragraph-hash set, and the conflation stamp. Agreement ratio is included so a
// confidence/grading divergence is also caught. The lifted DSL is folded in via
// the constraint identity (constraint_ids), which the report derives from the
// same document on both transports.
func parityDefectKey(d report.JSONDefect) string {
	spans := make([]string, 0, len(d.SourceSpans))
	for _, s := range d.SourceSpans {
		spans = append(spans, fmt.Sprintf("%s:%d-%d", s.File, s.StartLine, s.EndLine))
	}
	sort.Strings(spans)
	cids := append([]string(nil), d.ConstraintIDs...)
	sort.Strings(cids)
	hashes := append([]string(nil), d.ParagraphHash...)
	sort.Strings(hashes)
	return fmt.Sprintf("kind=%s|conf=%s|ratio=%g|spans=[%s]|cids=[%s]|hashes=[%s]|conflation=%s",
		d.Kind, d.Confidence, d.AgreementRatio,
		strings.Join(spans, ","), strings.Join(cids, ","), strings.Join(hashes, ","), d.Conflation)
}

func assertDefectsEqual(t *testing.T, cli, srv []report.JSONDefect) {
	t.Helper()
	if len(cli) != len(srv) {
		t.Errorf("PARITY BREAK [defects length]: cli=%d server=%d\ncli=%v\nserver=%v",
			len(cli), len(srv), parityDefectKeys(cli), parityDefectKeys(srv))
	}
	cliSet := map[string]int{}
	for _, d := range cli {
		cliSet[parityDefectKey(d)]++
	}
	srvSet := map[string]int{}
	for _, d := range srv {
		srvSet[parityDefectKey(d)]++
	}
	for k, n := range cliSet {
		if srvSet[k] != n {
			t.Errorf("PARITY BREAK [defects]: defect present %d× in CLI, %d× on server: %s", n, srvSet[k], k)
		}
	}
	for k, n := range srvSet {
		if cliSet[k] != n {
			t.Errorf("PARITY BREAK [defects]: defect present %d× on server, %d× in CLI: %s", n, cliSet[k], k)
		}
	}
	// Cross-check the lifted DSL set per matched defect: constraint_ids alone do
	// not prove the constraint STRUCTS rendered identically. Pair defects by key
	// and DeepEqual their sorted lifted_dsl.
	cliByKey := map[string]report.JSONDefect{}
	for _, d := range cli {
		cliByKey[parityDefectKey(d)] = d
	}
	for _, sd := range srv {
		cd, ok := cliByKey[parityDefectKey(sd)]
		if !ok {
			continue // length/identity mismatch already reported above.
		}
		if !reflect.DeepEqual(sortedLiftedDSL(cd), sortedLiftedDSL(sd)) {
			t.Errorf("PARITY BREAK [defects.lifted_dsl] for %s:\ncli=%+v\nserver=%+v",
				parityDefectKey(sd), cd.LiftedDSL, sd.LiftedDSL)
		}
		if cd.Explanation != sd.Explanation {
			t.Errorf("PARITY BREAK [defects.explanation] for %s: cli=%q server=%q",
				parityDefectKey(sd), cd.Explanation, sd.Explanation)
		}
	}
}

func sortedLiftedDSL(d report.JSONDefect) []string {
	out := make([]string, 0, len(d.LiftedDSL))
	for _, c := range d.LiftedDSL {
		bs, _ := json.Marshal(c)
		out = append(out, string(bs))
	}
	sort.Strings(out)
	return out
}

func parityDefectKeys(ds []report.JSONDefect) []string {
	out := make([]string, 0, len(ds))
	for _, d := range ds {
		out = append(out, parityDefectKey(d))
	}
	sort.Strings(out)
	return out
}

// --- Parity test 1: clean spec, both transports agree on the empty envelope. ---

// TestParityCleanSpecCLIvsServer proves the baseline contract: a clean spec
// (no defects, no diagnostics) renders the SAME envelope on both transports —
// schema_version, an empty defects[], an empty diagnostics[], and an identical
// coverage_loss summary (high=false). This is the floor of "one contract, two
// transports": if even the empty envelope diverges, every other run does too.
func TestParityCleanSpecCLIvsServer(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte(cleanSpecContent), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, specPath, []byte(cleanSpecContent), stubDir, cleanStubs)

	// CLI transport.
	cliEnv, cliCode := runCLICheckJSON(t, specPath, stubDir)
	if cliCode != exitOK {
		t.Fatalf("CLI clean spec exit = %d, want %d", cliCode, exitOK)
	}

	// Server transport — same content, same source_file (the CLI's path), same
	// (default) options.
	ts := newTestServer(t, stubDir)
	srvEnv, status := postCheckEnvelopeDirect(t, ts, cleanSpecContent, specPath, nil)
	if status != 200 {
		t.Fatalf("server clean spec status = %d, want 200", status)
	}

	assertEnvelopesEqual(t, cliEnv, srvEnv)

	// Spot-check the shape they agreed on so a future both-broke-identically
	// regression (parity holds but the contract changed) is still caught.
	if len(cliEnv.Defects) != 0 {
		t.Errorf("clean spec: expected 0 defects, got %d", len(cliEnv.Defects))
	}
	if cliEnv.Diagnostics == nil {
		t.Errorf("clean spec: diagnostics must be present (non-nil)")
	}
	if cliEnv.CoverageLoss.High {
		t.Errorf("clean spec: coverage_loss.high should be false")
	}
}

// --- Parity test 2: a contradiction-bearing spec, both transports agree. ---

// TestParityContradictionCLIvsServer is the headline defect-bearing parity
// proof: a spec WITH a contradiction renders an identical envelope on both
// transports — HTTP 200 (defects are data), the same single contradiction
// defect with the same kind, the same source-line spans, and the same
// confidence tier. Same input, two transports, one envelope.
func TestParityContradictionCLIvsServer(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; contradiction check requires it")
	}
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte(contradictionSpecContent), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, specPath, []byte(contradictionSpecContent), stubDir, contradictionDeadlineStubs)

	cliEnv, cliCode := runCLICheckJSON(t, specPath, stubDir)
	if cliCode != exitDefects {
		t.Fatalf("CLI contradiction exit = %d, want %d (defects)", cliCode, exitDefects)
	}

	ts := newTestServer(t, stubDir)
	srvEnv, status := postCheckEnvelopeDirect(t, ts, contradictionSpecContent, specPath, nil)
	if status != 200 {
		t.Fatalf("server contradiction status = %d, want 200 (defects are data)", status)
	}

	assertEnvelopesEqual(t, cliEnv, srvEnv)

	// Both must actually carry the contradiction (guards against a vacuous
	// pass where both produced empty sets identically).
	if len(srvEnv.Defects) == 0 {
		t.Fatalf("expected a contradiction defect on both transports, got none")
	}
	if srvEnv.Defects[0].Kind != "contradiction" {
		t.Errorf("defect kind = %q, want contradiction", srvEnv.Defects[0].Kind)
	}
	// The contradiction cites BOTH source paragraphs.
	if len(srvEnv.Defects[0].SourceSpans) != 2 {
		t.Errorf("contradiction should cite 2 source spans, got %d: %+v",
			len(srvEnv.Defects[0].SourceSpans), srvEnv.Defects[0].SourceSpans)
	}
}

// --- Parity test 3: a coverage-loss / diagnostics run, both transports agree. ---

// TestParityCoverageLossDiagnosticsCLIvsServer drives the diagnostics + coverage
// loss path through BOTH transports on the SAME partially-seeded spec and asserts
// the envelopes agree on the FULL diagnostics[] family (reason/span/advisory/
// source_file) AND on coverage_loss (total/distinct/threshold/high). This is the
// partiality contract: a machine consumer reading the server envelope learns the
// run was partial exactly as a CLI consumer does.
//
// Fixture (mirrors TestRunJSONDiagnosticsParity): 4 paragraphs; P1 is multi-modal
// and seeded with ZERO constraints → it lifts but fires an advisory
// lift_incomplete; P2..P4 are unseeded → each a stub miss → an llm_error drop.
// 3 of 4 distinct paragraphs dropped (0.75 > 0.5) → coverage_loss.high == true,
// and the CLI exits 4.
func TestParityCoverageLossDiagnosticsCLIvsServer(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	spec := "# Diagnostics parity fixture\n\n" +
		"The system shall log every request and shall retain logs for 90 days and must encrypt them at rest.\n\n" +
		"The system shall require a password of at least 12 characters.\n\n" +
		"The system shall lock an account after 5 failed login attempts.\n\n" +
		"The system shall release a locked account after 1 hour.\n"
	if err := os.WriteFile(specPath, []byte(spec), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}

	// Seed ONLY the multi-modal paragraph, with zero constraints, so it reads as
	// under-lifted (advisory lift_incomplete) rather than dropped. The other three
	// stay unseeded → stub-miss llm_error drops.
	multiModal := "The system shall log every request and shall retain logs for 90 days and must encrypt them at rest."
	stubDir := t.TempDir()
	seedStubsFromContentSome(t, specPath, []byte(spec), stubDir, map[string]liftFixture{
		multiModal: {Constraints: nil},
	})

	// CLI: --lift-samples=1 so a stub miss is a hard drop (the single sample
	// fails), matching the server's default sample handling on a deterministic
	// stub. Both transports run the SAME option, so parity holds.
	cliEnv, cliCode := runCLICheckJSON(t, specPath, stubDir, "--lift-samples=1")
	if cliCode != exitCoverageLoss {
		t.Fatalf("CLI exit = %d, want %d (coverage loss)", cliCode, exitCoverageLoss)
	}

	ts := newTestServer(t, stubDir)
	srvEnv, status := postCheckEnvelopeDirect(t, ts, spec, specPath, map[string]json.RawMessage{
		"lift_samples": json.RawMessage("1"),
	})
	if status != 200 {
		t.Fatalf("server status = %d, want 200 (coverage loss is data, not a transport error)", status)
	}

	assertEnvelopesEqual(t, cliEnv, srvEnv)

	// Guard against a vacuous pass: both must actually carry the diagnostics and
	// the high coverage-loss flag.
	if len(srvEnv.Diagnostics) == 0 {
		t.Fatalf("expected diagnostics on both transports, server had none")
	}
	if !srvEnv.CoverageLoss.High {
		t.Errorf("server coverage_loss.high = false, want true (3/4 dropped)")
	}
	if srvEnv.CoverageLoss.DistinctDropped != 3 {
		t.Errorf("server coverage_loss.distinct_dropped = %d, want 3 (advisory excluded)",
			srvEnv.CoverageLoss.DistinctDropped)
	}
	// Exactly one advisory (lift_incomplete) on each side.
	advisory := 0
	for _, d := range srvEnv.Diagnostics {
		if d.Advisory {
			advisory++
		}
	}
	if advisory != 1 {
		t.Errorf("server: expected exactly 1 advisory diagnostic (lift_incomplete), got %d", advisory)
	}
}

// --- Parity test 4: an option override threads identically through both. ---

// TestParityOptionOverrideCLIvsServer proves the OPTION channel reaches parity
// too: the same normative_gate=true override, passed as a CLI flag and as a JSON
// option, produces the same envelope. The gate suppresses an actor-hallucination
// contradiction, so this also exercises the suppression path on both transports.
func TestParityOptionOverrideCLIvsServer(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; contradiction check requires it")
	}
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte(gateSpecContent), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, specPath, []byte(gateSpecContent), stubDir, gateStubs)

	// gate ON via both transports → contradiction suppressed → empty defects on
	// both, identically.
	cliEnv, _ := runCLICheckJSON(t, specPath, stubDir, "--normative-gate=on")
	ts := newTestServer(t, stubDir)
	srvEnv, status := postCheckEnvelopeDirect(t, ts, gateSpecContent, specPath, map[string]json.RawMessage{
		"normative_gate": json.RawMessage("true"),
	})
	if status != 200 {
		t.Fatalf("server gate-on status = %d, want 200", status)
	}
	assertEnvelopesEqual(t, cliEnv, srvEnv)

	// And gate OFF via both transports → contradiction present → identical
	// non-empty defects. This proves the option actually moved the result on BOTH
	// transports (not a both-empty vacuous pass).
	cliOff, _ := runCLICheckJSON(t, specPath, stubDir, "--normative-gate=off")
	srvOff, statusOff := postCheckEnvelopeDirect(t, ts, gateSpecContent, specPath, map[string]json.RawMessage{
		"normative_gate": json.RawMessage("false"),
	})
	if statusOff != 200 {
		t.Fatalf("server gate-off status = %d, want 200", statusOff)
	}
	assertEnvelopesEqual(t, cliOff, srvOff)

	if len(cliOff.Defects) == 0 {
		t.Fatalf("gate off: expected the contradiction to surface, got 0 defects")
	}
	if len(cliEnv.Defects) >= len(cliOff.Defects) {
		t.Errorf("normative_gate=on must suppress the contradiction: on=%d off=%d defects",
			len(cliEnv.Defects), len(cliOff.Defects))
	}
}
