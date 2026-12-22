package session

import (
	"encoding/json"
	"sync"
	"testing"
	"time"
)

func TestCreateReturnsUniqueIDs(t *testing.T) {
	s := NewStore()
	const n = 10000
	seen := make(map[string]struct{}, n)
	for i := 0; i < n; i++ {
		id := s.Create("spec.md")
		if id == "" {
			t.Fatalf("Create returned empty id")
		}
		if _, dup := seen[id]; dup {
			t.Fatalf("Create returned duplicate id %q", id)
		}
		seen[id] = struct{}{}
	}
	if len(seen) != n {
		t.Fatalf("expected %d unique ids, got %d", n, len(seen))
	}
}

func TestAddRevisionNumberingAndRoundTrip(t *testing.T) {
	s := NewStore()
	id := s.Create("spec.md")

	before := time.Now()
	for i := 1; i <= 3; i++ {
		env := json.RawMessage(`{"rev":` + itoa(i) + `}`)
		st := LiftStats{ParagraphsTotal: 5, ParagraphsCached: i, ParagraphsLifted: 5 - i}
		rev, err := s.AddRevision(id, "content "+itoa(i), env, st)
		if err != nil {
			t.Fatalf("AddRevision %d: %v", i, err)
		}
		if rev.Num != i {
			t.Fatalf("revision %d: got Num %d", i, rev.Num)
		}
		if rev.CheckedAt.Before(before) {
			t.Fatalf("revision %d: CheckedAt %v not stamped (before %v)", i, rev.CheckedAt, before)
		}
		if string(rev.Envelope) != string(env) {
			t.Fatalf("revision %d: envelope round-trip mismatch: got %s want %s", i, rev.Envelope, env)
		}
		if rev.LiftStats != st {
			t.Fatalf("revision %d: lift stats round-trip mismatch: got %+v want %+v", i, rev.LiftStats, st)
		}
	}

	sess, ok := s.Get(id)
	if !ok {
		t.Fatalf("Get after revisions: not found")
	}
	if len(sess.Revisions) != 3 {
		t.Fatalf("expected 3 revisions, got %d", len(sess.Revisions))
	}
	for i, rev := range sess.Revisions {
		if rev.Num != i+1 {
			t.Fatalf("stored revision %d has Num %d", i, rev.Num)
		}
	}
}

func TestAddRevisionUnknownID(t *testing.T) {
	s := NewStore()
	_, err := s.AddRevision("nope", "x", nil, LiftStats{})
	if err != ErrNotFound {
		t.Fatalf("AddRevision unknown id: got err %v, want ErrNotFound", err)
	}
}

// TestAddStructuralRevisionStoresDocAndCarriesParentContent is the store-level
// proof of the structural revision: AddStructuralRevision
// records the post-move Doc AND the parent's Content (a move confirms/edits a
// lifted reading, it does not edit prose), numbers monotonically past the prior
// revision, and round-trips every field. It is the counterpart to
// TestAddRevisionNumberingAndRoundTrip for the lift-level revision.
func TestAddStructuralRevisionStoresDocAndCarriesParentContent(t *testing.T) {
	s := NewStore()
	id := s.Create("spec.md")

	// A content revision first (rev 1, empty Doc), then a structural revision
	// (rev 2) that carries the SAME content as its parent plus the post-move doc.
	parentContent := "The system shall close idle sessions."
	contentEnv := json.RawMessage(`{"rev":1}`)
	if _, err := s.AddRevision(id, parentContent, contentEnv, LiftStats{ParagraphsTotal: 2}); err != nil {
		t.Fatalf("AddRevision (parent content): %v", err)
	}

	doc := json.RawMessage(`{"schema_version":"v1","paragraphs":[{"hash":"h0"}]}`)
	structEnv := json.RawMessage(`{"rev":2,"defects":[]}`)
	structStats := LiftStats{ParagraphsTotal: 2, ParagraphsCached: 2, ParagraphsLifted: 0}

	before := time.Now()
	rev, err := s.AddStructuralRevision(id, parentContent, doc, structEnv, structStats)
	if err != nil {
		t.Fatalf("AddStructuralRevision: %v", err)
	}

	// Numbering is monotonic past the content revision.
	if rev.Num != 2 {
		t.Errorf("structural revision Num = %d, want 2 (one past the content revision)", rev.Num)
	}
	// The post-move Doc round-trips.
	if string(rev.Doc) != string(doc) {
		t.Errorf("structural revision Doc round-trip mismatch: got %s, want %s", rev.Doc, doc)
	}
	// It carries the SAME content as its parent (prose unchanged).
	if rev.Content != parentContent {
		t.Errorf("structural revision Content = %q, want the parent's %q (a move does not edit prose)", rev.Content, parentContent)
	}
	// Envelope and LiftStats round-trip, and the timestamp is stamped.
	if string(rev.Envelope) != string(structEnv) {
		t.Errorf("structural revision Envelope round-trip mismatch: got %s, want %s", rev.Envelope, structEnv)
	}
	if rev.LiftStats != structStats {
		t.Errorf("structural revision LiftStats round-trip mismatch: got %+v, want %+v", rev.LiftStats, structStats)
	}
	if rev.CheckedAt.Before(before) {
		t.Errorf("structural revision CheckedAt %v not stamped (before %v)", rev.CheckedAt, before)
	}

	// The Get snapshot carries BOTH revisions, with the Doc only on the
	// structural one — a content revision has an empty Doc by construction.
	sess, ok := s.Get(id)
	if !ok {
		t.Fatalf("Get after structural revision: not found")
	}
	if len(sess.Revisions) != 2 {
		t.Fatalf("expected 2 revisions, got %d", len(sess.Revisions))
	}
	if len(sess.Revisions[0].Doc) != 0 {
		t.Errorf("content revision (rev 1) must have an empty Doc, got %s", sess.Revisions[0].Doc)
	}
	if string(sess.Revisions[1].Doc) != string(doc) {
		t.Errorf("structural revision (rev 2) snapshot Doc = %s, want %s", sess.Revisions[1].Doc, doc)
	}
	if sess.Revisions[1].Content != parentContent {
		t.Errorf("structural revision snapshot Content = %q, want parent %q", sess.Revisions[1].Content, parentContent)
	}
}

// TestAddStructuralRevisionUnknownID: an unknown id is ErrNotFound, exactly like
// AddRevision (same locking and not-found contract — the "concurrent
// delete → 404" behaviour relies on this).
func TestAddStructuralRevisionUnknownID(t *testing.T) {
	s := NewStore()
	_, err := s.AddStructuralRevision("nope", "x", json.RawMessage(`{}`), nil, LiftStats{})
	if err != ErrNotFound {
		t.Fatalf("AddStructuralRevision unknown id: got err %v, want ErrNotFound", err)
	}
}

// TestGetSnapshotDocMutationIsolation is the Doc arm of the snapshot-isolation
// contract: the Get snapshot's Revisions slice is copied, so
// reassigning a snapshot revision's Doc (or appending a revision) does not leak
// back into the store. The Doc bytes themselves are shared by convention
// (callers must not mutate them in place, exactly like Envelope), but the slice
// header is the snapshot's own — so a snapshot-level reassignment is isolated.
func TestGetSnapshotDocMutationIsolation(t *testing.T) {
	s := NewStore()
	id := s.Create("spec.md")
	origDoc := json.RawMessage(`{"paragraphs":[{"hash":"h0"}]}`)
	if _, err := s.AddStructuralRevision(id, "v1", origDoc, json.RawMessage(`{}`), LiftStats{ParagraphsTotal: 1}); err != nil {
		t.Fatalf("AddStructuralRevision: %v", err)
	}

	snap, ok := s.Get(id)
	if !ok {
		t.Fatalf("Get: not found")
	}
	// Reassign the snapshot revision's Doc and append a fabricated revision.
	snap.Revisions[0].Doc = json.RawMessage(`{"HACKED":true}`)
	snap.Revisions = append(snap.Revisions, Revision{Num: 99, Doc: json.RawMessage(`{"injected":true}`)})

	again, ok := s.Get(id)
	if !ok {
		t.Fatalf("Get (second): not found")
	}
	if len(again.Revisions) != 1 {
		t.Fatalf("snapshot mutation leaked: revision count = %d, want 1", len(again.Revisions))
	}
	if string(again.Revisions[0].Doc) != string(origDoc) {
		t.Errorf("snapshot Doc reassignment leaked into the store: got %s, want %s", again.Revisions[0].Doc, origDoc)
	}
}

func TestGetUnknownReturnsFalse(t *testing.T) {
	s := NewStore()
	if sess, ok := s.Get("nope"); ok || sess != nil {
		t.Fatalf("Get unknown: got (%v, %v), want (nil, false)", sess, ok)
	}
}

func TestGetReturnsIsolatedSnapshot(t *testing.T) {
	s := NewStore()
	id := s.Create("spec.md")
	if _, err := s.AddRevision(id, "v1", json.RawMessage(`{}`), LiftStats{ParagraphsTotal: 1}); err != nil {
		t.Fatalf("AddRevision: %v", err)
	}

	snap, ok := s.Get(id)
	if !ok {
		t.Fatalf("Get: not found")
	}

	// Mutate the returned copy: rewrite a field, append a revision, change
	// nested data. None of this must touch the store's state.
	snap.SourceFile = "HACKED"
	snap.Revisions[0].Content = "HACKED"
	snap.Revisions = append(snap.Revisions, Revision{Num: 99, Content: "injected"})

	again, ok := s.Get(id)
	if !ok {
		t.Fatalf("Get (second): not found")
	}
	if again.SourceFile != "spec.md" {
		t.Fatalf("snapshot mutation leaked: SourceFile = %q", again.SourceFile)
	}
	if len(again.Revisions) != 1 {
		t.Fatalf("snapshot mutation leaked: revision count = %d, want 1", len(again.Revisions))
	}
	if again.Revisions[0].Content != "v1" {
		t.Fatalf("snapshot mutation leaked: Revisions[0].Content = %q, want %q", again.Revisions[0].Content, "v1")
	}
}

func TestDeleteIdempotentAndGetAfter(t *testing.T) {
	s := NewStore()
	id := s.Create("spec.md")

	if !s.Delete(id) {
		t.Fatalf("first Delete: got false, want true")
	}
	if s.Delete(id) {
		t.Fatalf("second Delete: got true, want false (idempotent)")
	}
	if _, ok := s.Get(id); ok {
		t.Fatalf("Get after Delete: got true, want false")
	}
}

// TestConcurrent is the -race gate: many goroutines create and revise
// distinct sessions, many hammer revisions on one shared session, and readers
// Get concurrently with the writers. There must be no race or panic, and the
// revision count for the shared session must equal the number of appends.
func TestConcurrent(t *testing.T) {
	s := NewStore()

	shared := s.Create("shared.md")

	const (
		distinctWorkers = 50
		revsPerDistinct = 20
		sharedWorkers   = 50
		revsPerShared   = 20
		readers         = 30
		readsPerReader  = 200
	)

	var wg sync.WaitGroup

	// Distinct sessions: each worker creates its own and revises it.
	for w := 0; w < distinctWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := s.Create("distinct.md")
			for r := 0; r < revsPerDistinct; r++ {
				if _, err := s.AddRevision(id, "x", json.RawMessage(`{}`), LiftStats{}); err != nil {
					t.Errorf("distinct AddRevision: %v", err)
					return
				}
			}
		}()
	}

	// Shared session: many writers append to the SAME session concurrently.
	for w := 0; w < sharedWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := 0; r < revsPerShared; r++ {
				if _, err := s.AddRevision(shared, "x", json.RawMessage(`{}`), LiftStats{}); err != nil {
					t.Errorf("shared AddRevision: %v", err)
					return
				}
			}
		}()
	}

	// Readers: Get the shared session while writers are mutating it. The
	// snapshot must be self-consistent (no torn reads / out-of-range).
	for w := 0; w < readers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := 0; r < readsPerReader; r++ {
				sess, ok := s.Get(shared)
				if !ok {
					t.Errorf("reader: shared session missing")
					return
				}
				// Touch every revision to surface any torn slice.
				for _, rev := range sess.Revisions {
					_ = rev.Num
				}
			}
		}()
	}

	wg.Wait()

	sess, ok := s.Get(shared)
	if !ok {
		t.Fatalf("shared session missing after run")
	}
	wantShared := sharedWorkers * revsPerShared
	if len(sess.Revisions) != wantShared {
		t.Fatalf("shared revision count = %d, want %d", len(sess.Revisions), wantShared)
	}
	// Numbering must be a contiguous 1..N regardless of interleaving.
	for i, rev := range sess.Revisions {
		if rev.Num != i+1 {
			t.Fatalf("shared revision at index %d has Num %d, want %d", i, rev.Num, i+1)
		}
	}
}

// TestCreateEvictsOldestOverCap is the bound proof: inserting more than
// maxSessions sessions caps the live count at maxSessions, evicts the oldest
// (FIFO by creation) first, retains the newest, and leaves a still-present
// session fully intact (its revisions round-trip). This is what keeps a
// long-running serve/mcp from growing the store unboundedly.
func TestCreateEvictsOldestOverCap(t *testing.T) {
	s := NewStore()

	const over = maxSessions + 50
	ids := make([]string, over)
	for i := range ids {
		ids[i] = s.Create("spec.md")
	}

	// The live count is capped, not the total inserted.
	if got := len(s.sessions); got != maxSessions {
		t.Fatalf("live session count = %d, want %d (cap)", got, maxSessions)
	}
	// order tracks sessions exactly — no stale ids accumulated.
	if got := len(s.order); got != maxSessions {
		t.Fatalf("order length = %d, want %d (in lockstep with sessions)", got, maxSessions)
	}

	// The oldest `over - maxSessions` ids were evicted oldest-first.
	evicted := over - maxSessions
	for i := 0; i < evicted; i++ {
		if _, ok := s.Get(ids[i]); ok {
			t.Fatalf("session ids[%d] should have been evicted (oldest-first) but is still present", i)
		}
	}
	// The newest maxSessions ids are all retained.
	for i := evicted; i < over; i++ {
		if _, ok := s.Get(ids[i]); !ok {
			t.Fatalf("session ids[%d] should be retained (within the newest %d) but is gone", i, maxSessions)
		}
	}

	// A still-present session is fully intact: add revisions to the newest
	// session and confirm they round-trip through the snapshot.
	newest := ids[over-1]
	for r := 1; r <= 3; r++ {
		if _, err := s.AddRevision(newest, "content "+itoa(r), json.RawMessage(`{"rev":`+itoa(r)+`}`), LiftStats{ParagraphsTotal: r}); err != nil {
			t.Fatalf("AddRevision on retained session: %v", err)
		}
	}
	sess, ok := s.Get(newest)
	if !ok {
		t.Fatalf("retained newest session missing")
	}
	if sess.SourceFile != "spec.md" {
		t.Fatalf("retained session SourceFile = %q, want %q", sess.SourceFile, "spec.md")
	}
	if len(sess.Revisions) != 3 {
		t.Fatalf("retained session revisions = %d, want 3", len(sess.Revisions))
	}
	for i, rev := range sess.Revisions {
		if rev.Num != i+1 {
			t.Fatalf("retained session revision %d has Num %d", i, rev.Num)
		}
	}
}

// itoa is a tiny local int-to-string to keep the test free of strconv noise
// in JSON-literal construction.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
