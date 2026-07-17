package llm

import (
	"os"
	"strings"
	"testing"
)

// TestExtractPrimaryCodeArtifact_PrefersCodeOverLongerOutputBlock reproduces a real
// 2026-07-17 defect from state.db: moonshot/kimi-k3 answered CODING:C1 ("write func
// Reverse(s string) string") with a CORRECT fenced ```go function PLUS a longer fenced
// verified-output block ("ok Reverse(\"hello\") = \"olleh\" ..."). The extractor picked
// the LONGEST block (the output), the harness could not find func Reverse in it, and it
// scored 0.05. The fixture is that exact recorded response.
func TestExtractPrimaryCodeArtifact_PrefersCodeOverLongerOutputBlock(t *testing.T) {
	raw, err := os.ReadFile("testdata/coding_multiblock_response.txt")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	art := extractPrimaryCodeArtifact(string(raw))

	if !strings.Contains(art.Code, "func Reverse(s string) string") {
		t.Fatalf("expected the ```go code block; got %d bytes: %.80q", len(art.Code), art.Code)
	}
	if strings.Contains(art.Code, `Reverse("hello") = "olleh"`) {
		t.Fatalf("extracted the verified-OUTPUT block instead of the code: %.80q", art.Code)
	}
	// End-to-end through the real harness parse step: the named function must be found.
	if _, ok := extractNamedGoStringFunction(normalizeGoArtifactSource(art.Code), "Reverse"); !ok {
		t.Fatalf("harness could not recover top-level func Reverse from the extracted artifact")
	}
}
