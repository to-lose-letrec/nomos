package lift

import (
	"context"
	"errors"
	"fmt"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// client.go is the BYOM ("bring your own model") lift backend: the AGENT driving
// the MCP session IS the lifter. Where StubClient replays per-paragraph lift JSON
// from content-hash files on disk (a dev/test fixture seam), ClientClient replays
// lift JSON the agent submitted IN MEMORY for one session, threaded through the
// request context. No model call, no API key, no files, no content-hash
// arithmetic the caller must perform — the server tells the agent which
// paragraphs to lift (open_lift_session) and the agent hands back the DSL
// (submit_lifts), which lands here keyed by chunk hash.
//
// The on-the-wire shape per entry is the SAME dsl.Paragraph JSON the stub and the
// API backends emit, so the downstream lift/coerce/check path is byte-identical
// regardless of who produced the lift.

// clientLiftsKey is the unexported context key under which a client-lift session
// stows the agent-supplied per-paragraph lift JSON (chunk hash → dsl.Paragraph
// JSON). Unexported + struct{}-typed so it can never collide with another
// package's context value.
type clientLiftsKey struct{}

// WithClientLifts returns a context carrying the agent-supplied lifts the
// ClientClient backend replays: a map from parse.Chunk.Hash to the dsl.Paragraph
// JSON the agent authored for that paragraph. The session tools build this map
// from a submit_lifts call and thread it into check.Check; ClientClient.Lift
// reads it back per chunk. A nil or absent map means "no client lifts available",
// which Lift reports as ErrClientLiftMissing rather than silently lifting nothing.
func WithClientLifts(ctx context.Context, lifts map[string]string) context.Context {
	return context.WithValue(ctx, clientLiftsKey{}, lifts)
}

// ClientClient is the agent-as-lifter LLMClient. It holds no state of its own:
// the per-session lift map rides on the context (WithClientLifts), so one
// process-global ClientClient serves every concurrent client-lift session
// without cross-talk — each Lift call reads only the map its own request carried.
type ClientClient struct{}

// ErrClientLiftMissing is returned by ClientClient.Lift when the context carries
// no lift for the requested chunk — either no map at all (the backend was invoked
// outside a primed client-lift call) or the agent omitted that paragraph. The
// session layer turns this into an actionable message naming the missing
// paragraph so the agent can resubmit.
var ErrClientLiftMissing = errors.New("lift: no client-supplied lift for paragraph")

// Lift returns the agent-supplied dsl.Paragraph JSON for chunk, read from the
// context map WithClientLifts installed. The vocab and schema arguments are
// ignored — the lift is pre-formed, exactly as for StubClient. A missing entry is
// ErrClientLiftMissing wrapping the chunk hash.
func (c *ClientClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	_ = vocab
	_ = schema
	lifts, _ := ctx.Value(clientLiftsKey{}).(map[string]string)
	if lifts == nil {
		return "", fmt.Errorf("%w: no client lifts in context (call submit_lifts)", ErrClientLiftMissing)
	}
	js, ok := lifts[chunk.Hash]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrClientLiftMissing, chunk.Hash)
	}
	return js, nil
}
