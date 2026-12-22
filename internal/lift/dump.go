package lift

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// dumpArtifact is the on-disk shape of one --lift-dump record: a single
// paragraph's lift, captured at every visible stage of the agreement gate.
// It is pure instrumentation — written to the dump directory only, never to
// the cache and never to stdout — so its schema is free to evolve without
// touching the determinism guarantee.
//
// PerSample holds each successful sample's constraint list EXACTLY as the
// agreement gate observed it (captured from the live samples slice inside
// sampleAndAgree, not reconstructed from the merge). Merge holds the
// post-agreement representative the gate selected. ServedFromCache is true when the merge came from a
// warm cache hit: in that case no sampling occurred this run, so PerSample is
// left nil rather than fabricated.
type dumpArtifact struct {
	// Paragraph identity.
	Hash       string `json:"hash"`
	SourceFile string `json:"source_file"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
	Text       string `json:"text"`

	// LiftIdentity is the model attribution string of the client (the
	// LiftIdentifier contract). Empty for clients that don't implement it
	// (the stub), which is itself a meaningful signal: "no model identity".
	LiftIdentity string `json:"lift_identity"`

	// ServedFromCache records whether Merge came from a cache hit rather than
	// a fresh N-sample lift. A cache-served paragraph has no per-sample stage.
	ServedFromCache bool `json:"served_from_cache"`

	// PerSample is each successful sample's constraint list, in sample order.
	// nil on a cache hit (no sampling occurred this run).
	PerSample [][]dsl.Constraint `json:"per_sample,omitempty"`

	// Merge is the post-agreement representative the gate selected.
	Merge []dsl.Constraint `json:"merge"`
}

// writeDumpArtifact serialises one paragraph's dumpArtifact to
// <dir>/<hash>.json. It is INSTRUMENTATION: any failure is returned for the
// caller to log as a stderr warning, never to abort the run. Callers invoke it
// only when Options.DumpDir is non-empty.
func writeDumpArtifact(dir string, art dumpArtifact) error {
	if err := dirExistsOrMkdir(dir); err != nil {
		return fmt.Errorf("mkdir dump dir %s: %w", dir, err)
	}
	bs, err := json.MarshalIndent(art, "", "  ")
	if err != nil {
		return fmt.Errorf("encode dump artifact: %w", err)
	}
	path := filepath.Join(dir, art.Hash+".json")
	if err := os.WriteFile(path, bs, 0o644); err != nil {
		return fmt.Errorf("write dump artifact %s: %w", path, err)
	}
	return nil
}

// liftIdentityOf returns the client's model-attribution string, or "" for a
// client that does not implement LiftIdentifier (the stub). This is the same
// accessor liftFingerprint uses, surfaced here so the dump records exactly the
// identity the cache keyed on.
func liftIdentityOf(client LLMClient) string {
	if id, ok := client.(LiftIdentifier); ok {
		return id.LiftIdentity()
	}
	return ""
}

// dumpArtifactFor builds the artifact for a freshly-lifted paragraph from the
// stages the agreement gate produced: the per-sample constraint lists and the
// merge representative. samples is captured live from sampleAndAgree, never reconstructed.
func dumpArtifactFor(opts Options, chunk parse.Chunk, merge dsl.Paragraph, samples []dsl.Paragraph) dumpArtifact {
	art := dumpArtifact{
		Hash:         chunk.Hash,
		SourceFile:   chunk.SourceFile,
		StartLine:    chunk.StartLine,
		EndLine:      chunk.EndLine,
		Text:         chunk.Text,
		LiftIdentity: liftIdentityOf(opts.LLMClient),
		Merge:        merge.Constraints,
	}
	for _, s := range samples {
		art.PerSample = append(art.PerSample, s.Constraints)
	}
	return art
}

// dumpArtifactFromCache builds the artifact for a cache-served paragraph. No
// sampling occurred this run, so PerSample stays nil and ServedFromCache is
// true; the merge is the cached paragraph's constraints.
func dumpArtifactFromCache(opts Options, chunk parse.Chunk, cached dsl.Paragraph) dumpArtifact {
	return dumpArtifact{
		Hash:            chunk.Hash,
		SourceFile:      chunk.SourceFile,
		StartLine:       chunk.StartLine,
		EndLine:         chunk.EndLine,
		Text:            chunk.Text,
		LiftIdentity:    liftIdentityOf(opts.LLMClient),
		ServedFromCache: true,
		Merge:           cached.Constraints,
	}
}
