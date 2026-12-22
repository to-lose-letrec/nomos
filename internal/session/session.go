// Package session is a pure, concurrency-safe in-memory store for spec
// editing sessions. A session holds an ordered list of revisions of one
// spec; an editing loop (human UI or agent) revises and re-checks against
// it. The store is deliberately pure: it depends only on the standard
// library (sync, crypto/rand, encoding/hex, encoding/json, time) and never
// imports internal/check or internal/lift. The HTTP layer runs the check
// pipeline and hands results in, so the store is testable in isolation.
package session

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// ErrNotFound is returned when an operation references a session id that the
// store does not hold.
var ErrNotFound = errors.New("session: session not found")

// LiftStats records what the lift cache did for one revision's check: how
// many paragraphs were considered, how many were served from cache, and how
// many were re-lifted. It rides in the session wrapper, never in the
// schema-v1 check envelope.
type LiftStats struct {
	ParagraphsTotal  int `json:"paragraphs_total"`
	ParagraphsCached int `json:"paragraphs_cached"`
	ParagraphsLifted int `json:"paragraphs_lifted"`
}

// Revision is one checked version of a session's spec: the spec text, the
// schema-v1 check envelope it produced, the lift statistics for that check,
// and when it was checked. Num is 1-based and monotonic within a session.
type Revision struct {
	Num      int             `json:"num"`
	Content  string          `json:"content"`
	Envelope json.RawMessage `json:"envelope"`
	// Doc carries the serialized post-move dsl.Document for a STRUCTURAL
	// revision — the lifted document with one correction move (repair,
	// answer, affirm) applied to its constraints. It is empty for a content
	// revision, which lifts afresh from prose and so has no accumulated
	// lift-level state to carry. Like Envelope, it
	// is a json.RawMessage (i.e. a []byte) that is shared by the Get snapshot
	// copy and treated as convention-immutable: callers must not mutate its
	// bytes in place.
	Doc       json.RawMessage `json:"doc,omitempty"`
	LiftStats LiftStats       `json:"lift_stats"`
	CheckedAt time.Time       `json:"checked_at"`
}

// Session is a server-side handle holding an ordered list of revisions of one
// spec.
type Session struct {
	ID         string     `json:"id"`
	SourceFile string     `json:"source_file"`
	Created    time.Time  `json:"created"`
	Revisions  []Revision `json:"revisions"`
}

// maxSessions caps how many sessions the store retains. A long-running
// serve/mcp process creates sessions and never auto-removes them, so without a
// bound the store grows unboundedly in memory. On insert past the cap the store
// evicts oldest-first (FIFO by creation order) — see Create. The value is
// deliberately generous: the demo and every test use a handful of sessions, so
// the cap is invisible to them and only engages on a genuinely long-lived
// server. It is a plain const, not a knob, to keep the store pure and
// configuration-free; a caller needing a different policy can layer its own
// store.
const maxSessions = 1024

// Store is a concurrency-safe in-memory map of session id to session. All
// mutating operations take the write lock; Get takes the read lock and
// returns a snapshot copy. The store is in-memory only — sessions do not
// survive a restart, and it is bounded at maxSessions with oldest-first
// eviction (see Create).
type Store struct {
	mu       sync.RWMutex
	sessions map[string]*Session
	// order holds session ids in insertion order, oldest first. It is the
	// FIFO eviction queue for the maxSessions bound and is mutated only under
	// mu, in lockstep with sessions: Create appends and (on eviction) trims the
	// front; Delete removes the matching id. Its length tracks len(sessions).
	order []string
}

// NewStore returns an empty, ready-to-use Store.
func NewStore() *Store {
	return &Store{sessions: make(map[string]*Session)}
}

// idLen is the number of random bytes per session id (hex-encoded to 32 hex
// chars). 128 bits of entropy makes collisions astronomically unlikely; the
// loop guard below is belt-and-suspenders against the impossible.
const idLen = 16

// newID returns a fresh hex-encoded random id.
func newID() (string, error) {
	b := make([]byte, idLen)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("session: generating id: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// Create allocates a new empty session for the given source file, stores it
// under a fresh random id, and returns the id. The id is generated from
// crypto/rand; the loop guards against the astronomically unlikely collision
// with an existing id.
//
// Create panics only if crypto/rand fails, which on a healthy system does
// not happen; a store-construction-time failure mode is not worth threading
// an error through every caller for. Callers that need the failure as a
// value should layer their own id source.
//
// The store is bounded at maxSessions: when a new session would push the count
// over the cap, Create first evicts the oldest sessions (FIFO by creation
// order, tracked in order) so the store cannot grow unboundedly on a
// long-running server. Eviction happens under the write lock alongside the
// insert, so order and sessions never diverge.
func (s *Store) Create(sourceFile string) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	for {
		id, err := newID()
		if err != nil {
			// crypto/rand failure is unrecoverable here; surface it
			// loudly rather than returning a zero id silently.
			panic(err)
		}
		if _, exists := s.sessions[id]; exists {
			continue
		}
		// Evict oldest-first until inserting this id leaves us at or under
		// the cap. A stale id in order (already Delete-d) is skipped without
		// counting as an eviction.
		for len(s.sessions) >= maxSessions && len(s.order) > 0 {
			oldest := s.order[0]
			s.order = s.order[1:]
			delete(s.sessions, oldest)
		}
		s.sessions[id] = &Session{
			ID:         id,
			SourceFile: sourceFile,
			Created:    time.Now(),
		}
		s.order = append(s.order, id)
		return id
	}
}

// AddRevision appends a new revision to the session, numbered one past the
// current revision count, stamped with the current time. It returns the
// stored revision (a copy) or ErrNotFound if the id is unknown.
func (s *Store) AddRevision(id, content string, env json.RawMessage, st LiftStats) (Revision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sess, ok := s.sessions[id]
	if !ok {
		return Revision{}, ErrNotFound
	}

	rev := Revision{
		Num:       len(sess.Revisions) + 1,
		Content:   content,
		Envelope:  env,
		LiftStats: st,
		CheckedAt: time.Now(),
	}
	sess.Revisions = append(sess.Revisions, rev)
	return rev, nil
}

// AddStructuralRevision appends a structural revision to the session. It is
// the lift-level counterpart to AddRevision: same numbering (one past the
// current revision count), same CheckedAt stamp, same locking and ErrNotFound
// behaviour, returning the stored revision (a copy). It differs only in that
// it records the post-move document in Doc.
//
// A structural revision carries the SAME content as its parent — a correction
// move confirms or edits a lifted reading, it does not edit prose — plus the
// serialized post-move dsl.Document in doc. This is the accumulated lift-level
// state the over-the-wire apply loop operates on, so the next move acts on the
// prior move's result rather than re-lifting unchanged prose.
// The doc bytes are
// opaque to this package; like env they are stored by reference and treated as
// convention-immutable.
func (s *Store) AddStructuralRevision(id, content string, doc, env json.RawMessage, st LiftStats) (Revision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sess, ok := s.sessions[id]
	if !ok {
		return Revision{}, ErrNotFound
	}

	rev := Revision{
		Num:       len(sess.Revisions) + 1,
		Content:   content,
		Envelope:  env,
		Doc:       doc,
		LiftStats: st,
		CheckedAt: time.Now(),
	}
	sess.Revisions = append(sess.Revisions, rev)
	return rev, nil
}

// Get returns a snapshot copy of the session and true, or nil and false if
// the id is unknown. The returned *Session is a deep-enough copy — the
// Session struct and its Revisions slice are copied under the read lock — so
// callers can read and mutate it freely without racing or corrupting the
// store's internal state. (Revision.Envelope and Revision.Doc are each a
// json.RawMessage, i.e. a []byte; the per-Revision slice copy carries the
// slice header, so both are shared with the store and are treated as immutable
// by convention — callers must not mutate envelope or doc bytes in place.)
func (s *Store) Get(id string) (*Session, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	sess, ok := s.sessions[id]
	if !ok {
		return nil, false
	}

	cp := *sess
	if sess.Revisions != nil {
		cp.Revisions = make([]Revision, len(sess.Revisions))
		copy(cp.Revisions, sess.Revisions)
	}
	return &cp, true
}

// Delete removes the session and reports whether it was present. It is
// idempotent: deleting an unknown id returns false without error.
func (s *Store) Delete(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.sessions[id]; !ok {
		return false
	}
	delete(s.sessions, id)
	// Keep the FIFO order queue in lockstep with sessions so it cannot
	// accumulate stale ids (and so len(order) tracks len(sessions)).
	for i, oid := range s.order {
		if oid == id {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	return true
}
