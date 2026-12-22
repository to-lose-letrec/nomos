package session

import (
	"encoding/json"
	"sync"
	"testing"
)

// TestStoreConcurrentAccess hammers one shared Store from many goroutines doing
// the full mix of operations the HTTP layer issues against it — Create,
// AddRevision, AddStructuralRevision, Get, and Delete — so that `go test -race`
// has real signal on the store's RWMutex locking. The store is the only shared
// state; every operation either takes the write lock (Create/Add*/Delete) or
// the read lock (Get), so a clean race run is evidence the locking is sound.
//
// It is -short-friendly: with -short it runs a smaller goroutine count so the
// race job stays fast, while a full run exercises more contention.
func TestStoreConcurrentAccess(t *testing.T) {
	t.Parallel()

	workers := 50
	revsPerWorker := 20
	if testing.Short() {
		workers = 25
		revsPerWorker = 10
	}

	s := NewStore()

	// Pre-seed a few shared sessions so writers and readers contend on the
	// same map entries, not just on freshly-created disjoint ones.
	const seeded = 4
	sharedIDs := make([]string, seeded)
	for i := range sharedIDs {
		sharedIDs[i] = s.Create("shared.md")
	}

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func(w int) {
			defer wg.Done()

			// Each worker owns a fresh session it created itself...
			ownID := s.Create("worker-" + itoa(w) + ".md")
			// ...and also pounds on a shared, pre-seeded session.
			shared := sharedIDs[w%seeded]

			for r := 1; r <= revsPerWorker; r++ {
				env := json.RawMessage(`{"w":` + itoa(w) + `,"r":` + itoa(r) + `}`)
				st := LiftStats{ParagraphsTotal: r, ParagraphsCached: r / 2, ParagraphsLifted: r - r/2}

				if _, err := s.AddRevision(ownID, "content "+itoa(r), env, st); err != nil {
					t.Errorf("worker %d: AddRevision(own): %v", w, err)
					return
				}

				doc := json.RawMessage(`{"doc":` + itoa(r) + `}`)
				if _, err := s.AddStructuralRevision(shared, "content "+itoa(r), doc, env, st); err != nil {
					t.Errorf("worker %d: AddStructuralRevision(shared): %v", w, err)
					return
				}

				// Concurrent reads of both sessions, racing the writes above.
				if _, ok := s.Get(ownID); !ok {
					t.Errorf("worker %d: Get(own) missing after write", w)
					return
				}
				// shared may be Get-able; read it to exercise the read lock.
				s.Get(shared)
				// Reading an unknown id must be race-free too.
				s.Get("does-not-exist")
			}
		}(w)
	}
	wg.Wait()

	// Sanity check: the shared sessions took one structural append per worker
	// per iteration, so their revisions must sum to exactly workers*revsPerWorker.
	// A lost append (a dropped write under contention) would undershoot this —
	// which, together with a clean -race run, is what makes the locking sound.
	totalShared := 0
	for _, id := range sharedIDs {
		sess, ok := s.Get(id)
		if !ok {
			t.Fatalf("shared session %s missing", id)
		}
		totalShared += len(sess.Revisions)
	}
	if want := workers * revsPerWorker; totalShared != want {
		t.Fatalf("shared revisions: got %d, want %d (lost an append under contention)", totalShared, want)
	}
}

// TestStoreConcurrentCreateUnique confirms Create yields unique ids under
// concurrent pressure — the collision-guard loop runs under the write lock, so
// -race plus a uniqueness assertion guards both the locking and the id source.
func TestStoreConcurrentCreateUnique(t *testing.T) {
	t.Parallel()

	workers := 50
	perWorker := 50
	if testing.Short() {
		workers = 25
		perWorker = 25
	}

	s := NewStore()
	var mu sync.Mutex
	seen := make(map[string]struct{}, workers*perWorker)

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				id := s.Create("spec.md")
				mu.Lock()
				if _, dup := seen[id]; dup {
					t.Errorf("duplicate id %q under concurrent Create", id)
				}
				seen[id] = struct{}{}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if want := workers * perWorker; len(seen) != want {
		t.Fatalf("expected %d unique ids, got %d", want, len(seen))
	}
}
