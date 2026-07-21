package pipeline

import (
	"context"
	"testing"
)

// TestExtractFirstJSONObject covers pulling the JSON object out of a model reply that may wrap it in
// prose or a markdown fence, and returning "" when there is no balanced object.
func TestExtractFirstJSONObject(t *testing.T) {
	cases := []struct{ in, want string }{
		{`{"understood":"x","done":"y"}`, `{"understood":"x","done":"y"}`},
		{"Here you go:\n```json\n{\"a\":1}\n```", `{"a":1}`},
		{`prefix {"a":{"b":2}} suffix`, `{"a":{"b":2}}`},
		{"no json here", ""},
		{"{ unbalanced", ""},
	}
	for _, c := range cases {
		if got := extractFirstJSONObject(c.in); got != c.want {
			t.Errorf("extractFirstJSONObject(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestSummarizeWorkOutputTask_NilServiceFallsBack proves the summary call fails soft: with no LLM
// service it returns "" so the card falls back to the raw title/description rather than erroring.
func TestSummarizeWorkOutputTask_NilServiceFallsBack(t *testing.T) {
	p := &Pipeline{} // llmSvc nil
	if got := p.summarizeWorkOutputTask(context.Background(), "req", "result", "delivered via write_file: x.md"); got != "" {
		t.Fatalf("nil llmSvc must yield empty summary, got %q", got)
	}
}
