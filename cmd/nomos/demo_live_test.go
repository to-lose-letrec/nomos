package main

import (
	"testing"

	"github.com/to-lose-letrec/nomos/internal/lift"
)

// TestResolveLiveProviderByEnv pins the "keyed by provider only" auto-detection: exactly
// one <PROVIDER>_API_KEY selects that provider; zero or more than one is a usage error.
// No network — it only exercises the env→provider selection, not the model call.
func TestResolveLiveProviderByEnv(t *testing.T) {
	// Clear both so the harness env can't leak a real key into the cases.
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("FIREWORKS_API_KEY", "")

	t.Run("zero keys is a usage error", func(t *testing.T) {
		if _, _, err := resolveLiveProvider(); err == nil {
			t.Fatal("expected an error when no provider key is set")
		}
	})

	t.Run("anthropic key selects anthropic", func(t *testing.T) {
		t.Setenv("ANTHROPIC_API_KEY", "x")
		t.Setenv("FIREWORKS_API_KEY", "")
		llm, prov, err := resolveLiveProvider()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if prov.name != "anthropic" {
			t.Fatalf("name = %q, want anthropic", prov.name)
		}
		if _, ok := llm.(*lift.AnthropicClient); !ok {
			t.Fatalf("built %T, want *lift.AnthropicClient", llm)
		}
	})

	t.Run("fireworks key selects fireworks with kimi-k3", func(t *testing.T) {
		t.Setenv("ANTHROPIC_API_KEY", "")
		t.Setenv("FIREWORKS_API_KEY", "y")
		llm, prov, err := resolveLiveProvider()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if prov.name != "fireworks" {
			t.Fatalf("name = %q, want fireworks", prov.name)
		}
		fc, ok := llm.(*lift.FireworksClient)
		if !ok {
			t.Fatalf("built %T, want *lift.FireworksClient", llm)
		}
		if fc.Model != liveFireworksModel {
			t.Fatalf("model = %q, want %q", fc.Model, liveFireworksModel)
		}
		if !fc.ForceToolCall {
			t.Fatal("ForceToolCall should be set (the nested schemas can't use strict response_format)")
		}
	})

	t.Run("multiple keys is an ambiguity error", func(t *testing.T) {
		t.Setenv("ANTHROPIC_API_KEY", "x")
		t.Setenv("FIREWORKS_API_KEY", "y")
		if _, _, err := resolveLiveProvider(); err == nil {
			t.Fatal("expected an ambiguity error when two provider keys are set")
		}
	})
}
