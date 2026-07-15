package agent

import (
	"testing"

	"roboticus/internal/llm"
)

// TestFabricatedActuationCallIndex locks the detection that decides WHEN 2B re-grounds: only a browser
// actuation call whose `ref` is present but outside the live read set (a fabrication) triggers the
// constrained re-decode. A valid ref, a non-actuation call, a read, or a missing ref is left alone.
func TestFabricatedActuationCallIndex(t *testing.T) {
	refs := []string{"e0", "e5", "e12"}
	mk := func(name, args string) llm.ToolCall {
		return llm.ToolCall{Function: llm.ToolCallFunc{Name: name, Arguments: args}}
	}
	cases := []struct {
		name  string
		calls []llm.ToolCall
		want  int
	}{
		{"valid ref kept", []llm.ToolCall{mk("browser_click", `{"ref":"e5"}`)}, -1},
		{"fabricated ref caught", []llm.ToolCall{mk("browser_click", `{"ref":"submit_button"}`)}, 0},
		{"non-browser tool ignored", []llm.ToolCall{mk("web_search", `{"ref":"nope"}`)}, -1},
		{"read ignored", []llm.ToolCall{mk("browser_read_page", `{}`)}, -1},
		{"missing ref left to normal path", []llm.ToolCall{mk("browser_type", `{"text":"hi"}`)}, -1},
		{"first fabrication among many", []llm.ToolCall{
			mk("browser_read_page", `{}`),
			mk("browser_click", `{"ref":"e0"}`),
			mk("browser_type", `{"ref":"fake","text":"x"}`),
		}, 2},
	}
	for _, c := range cases {
		if got := fabricatedActuationCallIndex(c.calls, refs); got != c.want {
			t.Errorf("%s: fabricatedActuationCallIndex = %d, want %d", c.name, got, c.want)
		}
	}
}

func TestExtractRefArg(t *testing.T) {
	cases := map[string]string{
		`{"ref":"e12"}`:            "e12",
		`{"ref":"e0","text":"hi"}`: "e0",
		`{"text":"no ref here"}`:   "",
		`not json`:                 "",
		`{}`:                       "",
	}
	for args, want := range cases {
		if got := extractRefArg(args); got != want {
			t.Errorf("extractRefArg(%q) = %q, want %q", args, got, want)
		}
	}
}
