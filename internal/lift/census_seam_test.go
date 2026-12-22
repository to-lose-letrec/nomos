package lift

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// seamCensus is the non-empty census the seam tests offer; its canonical
// surfaces are the substrings asserted to reach the assembled request.
func seamCensus() canon.Census {
	return canon.Census{
		Actors: []canon.CensusActor{
			{Canonical: "certificate_authority", Aliases: []string{"CA"}, Support: 2},
		},
		Acts: []canon.CensusAct{
			{Canonical: "send Content-Length on a 204 response", Distinguish: []string{"Content-Type"}, Support: 2},
		},
	}
}

// captureFireworks spins an httptest server that records the prompt content of
// the request it receives and returns an empty-constraints lift, so a test can
// assert what reached the wire.
func captureFireworks(t *testing.T, gotPrompt *string) *FireworksClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req openaiRequest
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if len(req.Messages) > 0 {
			*gotPrompt = req.Messages[0].Content
		}
		respondJSON(w, http.StatusOK, openaiResponse{
			Choices: []openaiChoice{{
				Message: openaiRespMessage{
					ToolCalls: []openaiToolCall{{
						ID: "c1", Type: "function",
						Function: openaiToolCallFn{Name: toolName, Arguments: `{"constraints":[]}`},
					}},
				},
			}},
		})
	}))
	t.Cleanup(srv.Close)
	return &FireworksClient{APIKey: "k", BaseURL: srv.URL}
}

// TestFireworksLiftWithCensusCarriesOfferBlocks proves the client's direct
// census-aware entry point folds the census into the assembled request.
func TestFireworksLiftWithCensusCarriesOfferBlocks(t *testing.T) {
	var got string
	c := captureFireworks(t, &got)
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: "h1", StartLine: 1, EndLine: 1, Text: "The CA shall send Content-Length."}
	if _, err := c.LiftWithCensus(context.Background(), chunk, nil, seamCensus(), dsl.JSONSchema()); err != nil {
		t.Fatalf("LiftWithCensus: %v", err)
	}
	for _, marker := range []string{"Document-level canonical vocabulary", "certificate_authority", "send Content-Length on a 204 response", "distinct from acts mentioning: Content-Type"} {
		if !strings.Contains(got, marker) {
			t.Errorf("census marker %q missing from assembled request:\n%s", marker, got)
		}
	}
}

// TestLiftSeamThreadsCensusToRequest is the census runtime-seam proof: it drives
// the REAL lift.Lift entry point (which routes parse chunks through
// sampleAndAgree → liftOnce → censusLifter.LiftWithCensus → BuildPromptCensus)
// with a non-empty opts.Census and a production FireworksClient, then asserts
// the census text reached the wire. In other words:
// opts.Census provably reaches BuildPromptCensus through the
// client, not just liftFingerprint.
func TestLiftSeamThreadsCensusToRequest(t *testing.T) {
	var got string
	c := captureFireworks(t, &got)
	chunks := []parse.Chunk{{SourceFile: "spec.md", Hash: "h1", StartLine: 1, EndLine: 1, Text: "The CA shall send Content-Length."}}
	_, err := Lift(context.Background(), chunks, Options{
		LLMClient:   c,
		NoCache:     true,
		SampleCount: 1,
		Census:      seamCensus(),
	})
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if !strings.Contains(got, "certificate_authority") || !strings.Contains(got, "send Content-Length on a 204 response") {
		t.Errorf("opts.Census did not reach the assembled request through the client seam:\n%s", got)
	}
}

// TestLiftSeamEmptyCensusByteIdentical proves the do-no-harm floor at the seam: an
// EMPTY opts.Census routes through plain Lift, producing a request whose prompt
// is byte-identical to a no-census run. The census-absent path is unaffected.
func TestLiftSeamEmptyCensusByteIdentical(t *testing.T) {
	var withEmpty, withNone string
	cEmpty := captureFireworks(t, &withEmpty)
	cNone := captureFireworks(t, &withNone)
	chunks := []parse.Chunk{{SourceFile: "spec.md", Hash: "h1", StartLine: 1, EndLine: 1, Text: "The system shall log."}}

	if _, err := Lift(context.Background(), chunks, Options{LLMClient: cEmpty, NoCache: true, SampleCount: 1, Census: canon.Census{}}); err != nil {
		t.Fatalf("empty-census Lift: %v", err)
	}
	if _, err := Lift(context.Background(), chunks, Options{LLMClient: cNone, NoCache: true, SampleCount: 1}); err != nil {
		t.Fatalf("no-census Lift: %v", err)
	}
	if withEmpty != withNone {
		t.Errorf("empty census must produce a byte-identical request to no census:\nempty:\n%q\nnone:\n%q", withEmpty, withNone)
	}
	if strings.Contains(withEmpty, "Document-level canonical vocabulary") {
		t.Errorf("empty census leaked census offer-blocks into the request:\n%s", withEmpty)
	}
}

// TestAnthropicLiftWithCensusCarriesOfferBlocks proves the Anthropic client's
// census-aware entry point folds the census in too (the other half of the
// closed seam — BOTH clients).
func TestAnthropicLiftWithCensusCarriesOfferBlocks(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req anthropicRequest
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if len(req.Messages) > 0 {
			got = req.Messages[0].Content
		}
		respondJSON(w, http.StatusOK, anthropicResponse{
			Content: []anthropicContentBlock{{
				Type: "tool_use", Name: toolName, Input: json.RawMessage(`{"constraints":[]}`),
			}},
		})
	}))
	defer srv.Close()

	c := &AnthropicClient{APIKey: "k", BaseURL: srv.URL}
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: "h1", StartLine: 1, EndLine: 1, Text: "The CA shall send Content-Length."}
	if _, err := c.LiftWithCensus(context.Background(), chunk, nil, seamCensus(), dsl.JSONSchema()); err != nil {
		t.Fatalf("LiftWithCensus: %v", err)
	}
	for _, marker := range []string{"Document-level canonical vocabulary", "certificate_authority", "send Content-Length on a 204 response"} {
		if !strings.Contains(got, marker) {
			t.Errorf("census marker %q missing from Anthropic request:\n%s", marker, got)
		}
	}
}
