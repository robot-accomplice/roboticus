package llm

import (
	"os"
	"strings"
	"testing"
)

// TestExtractPrimaryCodeArtifact_RecoversFileWrittenCode reproduces a real 2026-07-17
// benchmark defect: moonshot/kimi-k3 answered a CODING/moderate prompt ("write func
// Balanced(s string) string") with a CORRECT solution — but wrote it to a file via the
// write_file tool instead of pasting it inline. The grader extracted the escaped JSON
// tool-result envelope, found no top-level func Balanced, and scored it 0.05.
//
// The fixture mirrors that recorded response verbatim in structure (proof_type/
// artifact_write/exact-content). It is a re-completed copy: the stored DB content for
// the real row is TRUNCATED (roboticus clips tool-result content with "…(truncated)"),
// which is a SEPARATE defect that also breaks rescoring — the run-time grader saw the
// full response, only the stored copy is clipped.
func TestExtractPrimaryCodeArtifact_RecoversFileWrittenCode(t *testing.T) {
	raw, err := os.ReadFile("testdata/coding_filewrite_response.txt")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	art := extractPrimaryCodeArtifact(string(raw))

	// Must recover CLEAN Go source, not the escaped tool-result envelope.
	if strings.Contains(art.Code, `"proof_type"`) || strings.Contains(art.Code, `\n`) {
		t.Fatalf("recovered the JSON envelope, not clean Go (grader would fail to compile it):\n%.160q", art.Code)
	}
	if !strings.HasPrefix(art.Code, "package main") {
		t.Fatalf("expected recovered artifact to start with the written Go file; got:\n%.160q", art.Code)
	}
	if !strings.Contains(art.Code, "func Balanced(s string) string") {
		t.Fatalf("expected top-level func Balanced in recovered artifact; got %d chars", len(art.Code))
	}
}
