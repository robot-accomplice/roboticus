package policy

import (
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
)

// A call that another rule denies never runs, so it must not use the rate-limit budget. Two
// oversized calls are denied by validation; the next valid call must still be allowed.
func TestEngine_DeniedCallsDoNotUseTheRateLimit(t *testing.T) {
	e := NewEngine(Config{MaxParamBytes: 16, RateLimitPerMinute: 1})
	big := &ToolCallRequest{ToolName: "echo", Arguments: `{"x":"` + strings.Repeat("a", 64) + `"}`, Authority: core.AuthorityOperator}
	for i := 0; i < 2; i++ {
		if res := e.Evaluate(big); !res.Denied() || res.Rule == "rate_limit" {
			t.Fatalf("oversized call %d: %+v, want a validation denial", i, res)
		}
	}
	if res := e.Evaluate(&ToolCallRequest{ToolName: "echo", Arguments: `{}`, Authority: core.AuthorityOperator}); res.Denied() {
		t.Fatalf("valid call denied after two refused calls: %+v", res)
	}
}

// The rate limit keeps only the tools called in the last minute: a model can name any tool,
// and a map keyed by every name ever seen grows without limit.
func TestRateLimitRule_DropsToolsWithNoRecentCall(t *testing.T) {
	r := &rateLimitRule{maxPerMinute: 5, calls: map[string][]time.Time{
		"old_a": {time.Now().Add(-2 * time.Minute)},
		"old_b": {},
	}}
	r.Evaluate(&ToolCallRequest{ToolName: "new"}, nil)
	if len(r.calls) != 1 || len(r.calls["new"]) != 1 {
		t.Fatalf("calls = %v, want only the new tool", r.calls)
	}
}
