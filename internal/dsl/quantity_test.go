package dsl

import "testing"

// TestCanonicalizeQuantityFold pins the same-quantity fold: surface variants of
// the certificate serial — "serial number", "serialNumber", "serial" — all
// canonicalize to one key, so two bounds about that quantity collide on one Int
// in lowering. This is the load-bearing cross-paragraph join.
func TestCanonicalizeQuantityFold(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"serial number", "serial"},
		{"serialNumber", "serial"},
		{"the serial number", "serial"},
		{"serial", "serial"},
	}
	for _, c := range cases {
		if got := CanonicalizeQuantity(c.in); got != c.want {
			t.Errorf("CanonicalizeQuantity(%q) = %q; want %q", c.in, got, c.want)
		}
	}
	// Equivalence is the property the fold exists to guarantee.
	if CanonicalizeQuantity("serial number") != CanonicalizeQuantity("serial") {
		t.Errorf("'serial number' and 'serial' must canonicalize equal")
	}
}

// TestCanonicalizeQuantityIdentifierSurfaceFold pins the synonym fold (fold A) on the
// value domain: the three separator/case surfaces of the certificate serial —
// snake_case "serial_number", camelCase "serialNumber", and space-separated
// "serial number" — all canonicalize to "serial". The separator/case split runs
// BEFORE tokenization, exposing the "number" sub-token of the fused camelCase
// form so the (quantity) stop word drops it. ("serialNumber" no longer relies
// on the serialnumber synonym — the split reaches it first — but that synonym
// still covers any residual single-token form.)
func TestCanonicalizeQuantityIdentifierSurfaceFold(t *testing.T) {
	snake := CanonicalizeQuantity("serial_number")
	camel := CanonicalizeQuantity("serialNumber")
	spaced := CanonicalizeQuantity("serial number")
	if snake != "serial" || camel != "serial" || spaced != "serial" {
		t.Fatalf("serial surfaces must all fold to \"serial\": serial_number=%q serialNumber=%q \"serial number\"=%q", snake, camel, spaced)
	}
	if snake != camel || camel != spaced {
		t.Fatalf("separator/case fold violated: the three serial surfaces must canonicalize equal")
	}

	// A multi-word camelCase identifier splits into its constituent words.
	if got, want := CanonicalizeQuantity("maxRetryCount"), "max retry count"; got != want {
		t.Fatalf("camelCase split violated: CanonicalizeQuantity(%q) = %q, want %q", "maxRetryCount", got, want)
	}
	if CanonicalizeQuantity("max_retry_count") != CanonicalizeQuantity("maxRetryCount") {
		t.Fatalf("snake/camel fold violated: \"max_retry_count\" must canonicalize equal to \"maxRetryCount\"")
	}
}

// TestCanonicalizeQuantityX509Distinctness is the MANDATORY X.509 regression:
// the separator/case split must NOT cross-fuse distinct compound identifiers.
// pkix's serialNumber, telephoneNumber, and telexNumber are DIFFERENT X.509
// fields; after the split drops the shared "number" sub-token they must remain
// DISTINCT (serial != telephone != telex), proving the fold joins only surface
// variants of the SAME identifier — never two genuinely different ones.
func TestCanonicalizeQuantityX509Distinctness(t *testing.T) {
	serial := CanonicalizeQuantity("serialNumber")
	telephone := CanonicalizeQuantity("telephoneNumber")
	telex := CanonicalizeQuantity("telexNumber")
	if serial == telephone || telephone == telex || serial == telex {
		t.Fatalf("X.509 distinctness violated: serialNumber=%q telephoneNumber=%q telexNumber=%q must all differ", serial, telephone, telex)
	}
	if serial != "serial" || telephone != "telephone" || telex != "telex" {
		t.Fatalf("X.509 fold target wrong: got serial=%q telephone=%q telex=%q", serial, telephone, telex)
	}
}

// TestCanonicalizeQuantitySerialTTLDistinct is the existing distinctness control
// (serial != ttl): the separator/case split must leave it holding.
func TestCanonicalizeQuantitySerialTTLDistinct(t *testing.T) {
	if CanonicalizeQuantity("serial_number") == CanonicalizeQuantity("ttl") {
		t.Fatalf("serial != ttl distinctness control violated")
	}
	if CanonicalizeQuantity("serialNumber") == CanonicalizeQuantity("ttl") {
		t.Fatalf("serial != ttl distinctness control violated")
	}
}

// TestCanonicalizeQuantityPrecision pins the precision contract: two DIFFERENT
// quantities must NOT fold onto one key, even when their bounds look compatible.
// Folding distinct quantities would manufacture a false contradiction by joining
// unrelated bounds onto a single Int. This is the value-domain analogue of the
// synonym-fold's 0-FP control.
func TestCanonicalizeQuantityPrecision(t *testing.T) {
	a := CanonicalizeQuantity("serial number")
	b := CanonicalizeQuantity("sequence number")
	if a == b {
		t.Errorf("distinct quantities folded together: %q == %q (both %q)", "serial number", "sequence number", a)
	}
	// A second distinct pair: TTL vs port are unrelated numeric quantities.
	if CanonicalizeQuantity("ttl") == CanonicalizeQuantity("port") {
		t.Errorf("ttl and port must not canonicalize equal")
	}
}
