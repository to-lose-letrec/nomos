package actionidentity

import "testing"

// TestPlausiblySameAct is the precision/recall table for the candidate pre-filter.
// The contract (plausible.go): true iff the two surfaces' OBJECT token sets overlap
// by Jaccard >= 1/4 AND their head verbs differ AND their canonical forms are NOT
// identical. A false "plausible" only costs the user a dismissal; the firings it
// MUST avoid are the channel-flooders — canonically-identical pairs (a detector
// collision), shared-verb-only pairs, and two different acts that merely share one
// incidental token among otherwise-different objects (the whole-doc question noise).
func TestPlausiblySameAct(t *testing.T) {
	cases := []struct {
		name    string
		a, b    string
		want    bool
		because string
	}{
		{
			name:    "shared_object_diverging_verbs_blink_pulse",
			a:       "blink the amber phase",
			b:       "pulse the amber signal",
			want:    true,
			because: "head verbs differ (blink/pulse) and 'amber' is a shared content token",
		},
		{
			name:    "shared_object_diverging_verbs_register_record",
			a:       "register a thermal event",
			b:       "record a thermal event",
			want:    true,
			because: "head verbs differ (register/record), 'thermal'/'event' are shared content",
		},
		{
			name:    "canon_identical_synonym_fold_deny_reject",
			a:       "deny the request",
			b:       "reject the request",
			want:    false,
			because: "reject folds to deny: identical canonical form is a detector collision, not a near-miss",
		},
		{
			name:    "canon_identical_same_surface",
			a:       "send a response",
			b:       "send the response",
			want:    false,
			because: "same canonical form after article strip: a detector collision, not a near-miss",
		},
		{
			name:    "stop_word_only_overlap",
			a:       "open the door",
			b:       "close the window",
			want:    false,
			because: "only the stripped article 'the' is shared; no content token survives as overlap",
		},
		{
			name:    "clearly_distinct_acts",
			a:       "cache the object",
			b:       "encrypt the file",
			want:    false,
			because: "no shared content token and unrelated verbs: distinct acts",
		},
		{
			name:    "shared_verb_different_object",
			a:       "deny the request",
			b:       "deny the payment",
			want:    false,
			because: "identical head verb is the same-verb case, not the same-act-two-names near-miss",
		},
		{
			name:    "incidental_overlap_status_vs_error_code",
			a:       "respond with the HTTP 400 status code",
			b:       "include an error code or other error information",
			want:    false,
			because: "objects share only 'code' (Jaccard 1/7 ~ 0.14) — two different acts, the RFC 6750 whole-doc question FP",
		},
		{
			name:    "incidental_overlap_method",
			a:       "evaluate the condition prior to performing the method",
			b:       "perform the requested method",
			want:    false,
			because: "objects share only 'method' (Jaccard 1/5 = 0.20) — evaluate-before vs do; the RFC 7232 whole-doc question FP (no per-domain list needed)",
		},
		{
			name:    "incidental_overlap_response",
			a:       "generate a 304 Not Modified response",
			b:       "send a validator header field in the response",
			want:    false,
			because: "objects share only 'response' (Jaccard ~0.14) — different acts; the overlap model rejects it without listing 'response'",
		},
		{
			name:    "substantial_overlap_shared_response_fires",
			a:       "cache the response body",
			b:       "store the response payload",
			want:    true,
			because: "objects {response,body} vs {response,payload} overlap 1/3 >= 1/4 — a genuine same-act rename; 'response' is fine when the objects substantially coincide",
		},
		{
			name:    "substantial_overlap_diverging_verbs",
			a:       "log the audit trail",
			b:       "record the audit trail",
			want:    true,
			because: "identical objects {audit,trail} under diverging verbs (Jaccard 1.0) — a real near-miss",
		},
		{
			name:    "empty_action_either_side",
			a:       "",
			b:       "pulse the amber signal",
			want:    false,
			because: "an empty canonical form has no content token to share",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// nil docGeneric = pure pair-local Jaccard (the doc-frequency exclusion
			// is exercised separately, in TestPlausiblySameActDocGeneric and at the
			// Probe level).
			if got := PlausiblySameAct(tc.a, tc.b, nil); got != tc.want {
				t.Errorf("PlausiblySameAct(%q, %q) = %v, want %v (%s)", tc.a, tc.b, got, tc.want, tc.because)
			}
			// The filter is symmetric in its two arguments: a near-miss does not
			// depend on argument order.
			if got := PlausiblySameAct(tc.b, tc.a, nil); got != tc.want {
				t.Errorf("PlausiblySameAct(%q, %q) [swapped] = %v, want %v (must be symmetric)", tc.b, tc.a, got, tc.want)
			}
		})
	}
}

// TestPlausiblySameActDocGeneric pins the document-frequency exclusion: two acts
// that coincide ONLY on structural-scaffolding tokens ("header field") do NOT fire
// once those tokens are document-generic, while a pair sharing a DISTINCTIVE token
// still fires. This is the RFC 7233 residual ("inspect the Content-Range header
// field" vs "generate the If-Range header field").
func TestPlausiblySameActDocGeneric(t *testing.T) {
	generic := map[string]bool{"header": true, "field": true}

	// Coincide only on the generic "header field"; distinctive heads differ
	// (content-range vs if-range) → suppressed once generics are excluded.
	if PlausiblySameAct("inspect the content-range header field", "generate the if-range header field", generic) {
		t.Error("acts sharing only generic scaffolding (header/field) must not fire when those are document-generic")
	}
	// Without the doc-generic set, pure Jaccard DOES fire (header+field overlap) —
	// proving the exclusion is what suppresses it, not some other gate.
	if !PlausiblySameAct("inspect the content-range header field", "generate the if-range header field", nil) {
		t.Error("control: with no doc-generic set, the two generic tokens push Jaccard over threshold (this is the residual the exclusion fixes)")
	}
	// A distinctive shared token survives the exclusion and still fires.
	if !PlausiblySameAct("pulse the amber header field", "blink the amber header field", generic) {
		t.Error("a distinctive shared token (amber) must still fire even when header/field are excluded")
	}
}
