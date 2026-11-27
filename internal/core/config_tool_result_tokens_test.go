package core

import "testing"

// agent.tool_result_context_bytes became agent.tool_result_context_tokens (KOP-174). An operator who
// set the old key must keep the same budget, so the bytes convert to tokens once at load.
func TestParseBytes_ConvertsDeprecatedToolResultContextBytes(t *testing.T) {
	cases := map[string]struct {
		toml string
		want int
	}{
		"old key converts at the bytes-per-token ratio": {"[agent]\ntool_result_context_bytes = 32768\n", 32768 / ToolResultBytesPerToken},
		"old disable stays disabled":                    {"[agent]\ntool_result_context_bytes = -1\n", -1},
		"new key wins over the old key":                 {"[agent]\ntool_result_context_bytes = 32768\ntool_result_context_tokens = 500\n", 500},
		"neither key means auto":                        {"[agent]\n", 0},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			res := NewConfigParser(nil, nil).ParseBytes([]byte(tc.toml), "test")
			if res.Config == nil {
				t.Fatalf("no config: %v", res.Err)
			}
			if got := res.Config.Agent.ToolResultContextTokens; got != tc.want {
				t.Fatalf("ToolResultContextTokens = %d, want %d", got, tc.want)
			}
		})
	}
}
