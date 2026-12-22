package solve

import "testing"

// TestParseZ3Version exercises parseZ3Version across the real `z3 --version`
// shapes (with and without the " - 64 bit" suffix and patch component) plus a
// malformed string that must be rejected.
func TestParseZ3Version(t *testing.T) {
	tests := []struct {
		name   string
		in     string
		want   z3Version
		wantOK bool
	}{
		{"full with suffix", "Z3 version 4.8.12 - 64 bit", z3Version{4, 8, 12}, true},
		{"newer with suffix", "Z3 version 4.13.0 - 64 bit", z3Version{4, 13, 0}, true},
		{"no suffix", "Z3 version 4.7.1", z3Version{4, 7, 1}, true},
		{"major.minor only", "Z3 version 4.8", z3Version{4, 8, 0}, true},
		{"garbage", "garbage", z3Version{}, false},
		{"empty", "", z3Version{}, false},
		{"non-numeric major", "Z3 version x.y.z", z3Version{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseZ3Version(tt.in)
			if ok != tt.wantOK {
				t.Fatalf("parseZ3Version(%q) ok = %v, want %v", tt.in, ok, tt.wantOK)
			}
			if ok && got != tt.want {
				t.Fatalf("parseZ3Version(%q) = %+v, want %+v", tt.in, got, tt.want)
			}
		})
	}
}

// TestZ3VersionOrdering locks the comparison the warning gate relies on:
// 4.7.1 < 4.8.0 < 4.8.12 < 4.13.0.
func TestZ3VersionOrdering(t *testing.T) {
	ascending := []string{"4.7.1", "4.8.0", "4.8.12", "4.13.0"}
	parsed := make([]z3Version, len(ascending))
	for i, s := range ascending {
		v, ok := parseZ3Version("version " + s)
		if !ok {
			t.Fatalf("parseZ3Version(%q) failed", s)
		}
		parsed[i] = v
	}
	for i := 0; i+1 < len(parsed); i++ {
		if !parsed[i].less(parsed[i+1]) {
			t.Errorf("expected %s < %s", ascending[i], ascending[i+1])
		}
		if parsed[i+1].less(parsed[i]) {
			t.Errorf("expected NOT %s < %s", ascending[i+1], ascending[i])
		}
	}
	// Equality is not strictly-less in either direction.
	v, _ := parseZ3Version("version 4.8.0")
	if v.less(v) {
		t.Errorf("a version must not be strictly less than itself")
	}
}

// TestVersionWarningBelowMin asserts the warning gate against minTestedZ3:
// a version below the floor warns, one at or above it is silent, an
// unparseable detected string warns, and a failed probe (ok=false) warns.
// The version cache is seeded directly so the test neither spawns z3 nor
// depends on the host's installed version.
func TestVersionWarningBelowMin(t *testing.T) {
	tests := []struct {
		name        string
		entry       versionCacheEntry
		wantWarning bool
	}{
		{"below min warns", versionCacheEntry{raw: "4.7.1", ok: true}, true},
		{"at min silent", versionCacheEntry{raw: "4.8.0", ok: true}, false},
		{"above min silent", versionCacheEntry{raw: "4.8.12", ok: true}, false},
		{"far above min silent", versionCacheEntry{raw: "4.13.0", ok: true}, false},
		{"unparseable detected warns", versionCacheEntry{raw: "garbage", ok: true}, true},
		{"probe failed warns", versionCacheEntry{ok: false}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Unique key per case so the seeded entry is the one Version returns,
			// and so cases do not collide in the package-global cache.
			binary := "test-z3-" + tt.name
			versionCache.Store(binary, tt.entry)
			defer versionCache.Delete(binary)

			got := versionWarning(binary)
			if tt.wantWarning && got == "" {
				t.Fatalf("expected a warning for %+v, got none", tt.entry)
			}
			if !tt.wantWarning && got != "" {
				t.Fatalf("expected no warning for %+v, got %q", tt.entry, got)
			}
		})
	}
}

// TestVersionCacheMemoizes confirms Version returns a cached entry without
// re-probing: a pre-seeded entry under a binary name that does not exist on
// PATH must be returned verbatim (a real probe of that name would fail).
func TestVersionCacheMemoizes(t *testing.T) {
	binary := "test-z3-cache-nonexistent-x9f2"
	versionCache.Store(binary, versionCacheEntry{raw: "4.99.0", ok: true})
	defer versionCache.Delete(binary)

	got, ok := Version(binary)
	if !ok || got != "4.99.0" {
		t.Fatalf("Version(%q) = (%q, %v), want (\"4.99.0\", true) from cache", binary, got, ok)
	}
}
