package lower

import (
	"encoding/json"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// FuzzLowerIngest fuzzes the bring-your-own-model lift-ingestion chain:
//
//	caller JSON bytes -> json.Unmarshal into dsl.Paragraph
//	  -> the dsl normalizers the lowering applies (NormalizeOnlyIf,
//	     NormalizeMandate, NormalizeWhenAll), per constraint
//	  -> lower.Lower([]dsl.Paragraph{p})
//
// This is exactly the order lower.addConstraint runs the normalizers in (see
// lower.go: NormalizeOnlyIf -> NormalizeMandate -> NormalizeWhenAll), replayed
// here on the unmarshalled paragraph so the fuzz body exercises the same
// boundary a BYOM submission flows through.
//
// INVARIANT: for ANY caller JSON, this chain must NEITHER panic NOR fail to
// terminate. A malformed/partial JSON body is the caller's problem and is
// handled elsewhere (the submit_lifts path returns a 400) — an unmarshal error
// is therefore a clean return here, NOT a crash. No particular Script content
// is required; only no-panic + termination.
//
// Run seed-only with:
//
//	go test ./internal/lower/ -run FuzzLowerIngest -count=1
func FuzzLowerIngest(f *testing.F) {
	// Valid single-constraint paragraph.
	f.Add(`{"hash":"p1","start_line":1,"end_line":1,"text":"The server shall issue a token.","constraints":[{"id":"p1:0","kind":"obligation","actor":"server","action":"issue_token"}]}`)

	// Two-constraint contradiction (obligation + prohibition on the same act).
	f.Add(`{"hash":"p2","start_line":1,"end_line":2,"text":"The server shall issue a token. The server shall not issue a token.","constraints":[{"id":"p2:0","kind":"obligation","actor":"server","action":"issue_token"},{"id":"p2:1","kind":"prohibition","actor":"server","action":"issue_token"}]}`)

	// Empty constraints array.
	f.Add(`{"constraints":[]}`)

	// Malformed / partial JSON (must produce a clean unmarshal error, not a crash).
	f.Add(`{"constraints":[{"id":"x","kind":`)

	// Unknown kind / missing fields: an unrecognised kind hits addConstraint's
	// default branch (comment, no assertion); missing actor/action are zero
	// strings; a constraint that is entirely fields-absent is also fine.
	f.Add(`{"hash":"p3","constraints":[{"id":"p3:0","kind":"telepathy","actor":"server"},{"id":"p3:1"}]}`)

	// Real paragraph pulled from testdata/real/whole/rfc7231-status-codes.cleanlifts.json
	// (a two-obligation paragraph, one conditional on request_method != HEAD).
	f.Add(`{"hash":"9304a159b7369d2ce43761b3d9c05e8b10dc27933feb985e37e4812c992c8a2e","source_file":"rfc7231-status-codes.md","start_line":5,"end_line":10,"text":"The 4xx (Client Error) class of status code indicates that the client\nseems to have erred.  Except when responding to a HEAD request, the\nserver SHOULD send a representation containing an explanation of the\nerror situation, and whether it is a temporary or permanent\ncondition.  These status codes are applicable to any request method.\nUser agents SHOULD display any included representation to the user.","constraints":[{"id":"9304a159b7369d2ce43761b3d9c05e8b10dc27933feb985e37e4812c992c8a2e:0","kind":"obligation","actor":"server","action":"send a representation containing an explanation of the error situation","when":{"variable":"request_method","op":"!=","value":"HEAD"}},{"id":"9304a159b7369d2ce43761b3d9c05e8b10dc27933feb985e37e4812c992c8a2e:1","kind":"obligation","actor":"user agent","action":"display any included representation to the user"}]}`)

	// Real paragraph pulled from
	// testdata/real/findings/http-content-length-options-204-natural.detectlifts.json
	// (a conditional obligation, when payload_body_present == false).
	f.Add(`{"hash":"5a9a499c588ccbd3797e2f7065f13d4f23c19501de58ae09afa81f148ca0a953","source_file":"http-content-length-options-204-natural.md","start_line":3,"end_line":3,"text":"A server MUST generate a Content-Length field with a value of \"0\" if no payload body is to be sent in the response.","constraints":[{"kind":"obligation","actor":"server","action":"send a Content-Length header field in the response","when":{"variable":"payload_body_present","op":"==","value":"false"},"id":"5a9a499c588ccbd3797e2f7065f13d4f23c19501de58ae09afa81f148ca0a953:0"}]}`)

	f.Fuzz(func(t *testing.T, in string) {
		var p dsl.Paragraph
		if err := json.Unmarshal([]byte(in), &p); err != nil {
			// Malformed caller JSON — handled upstream (submit_lifts rejects with
			// 400), not a crash. Nothing to lower.
			return
		}

		// Replay the normalize order lower.addConstraint applies, per constraint,
		// before lowering. Lower itself re-runs these (idempotently), so this is a
		// faithful, harmless replay of the ingestion boundary.
		for i := range p.Constraints {
			c := p.Constraints[i]
			c = c.NormalizeOnlyIf()
			c = c.NormalizeMandate()
			c = c.NormalizeWhenAll()
			p.Constraints[i] = c
		}

		// Invariant under test: this must not panic and must terminate. The
		// returned Script is intentionally not inspected.
		_ = Lower([]dsl.Paragraph{p})
	})
}
