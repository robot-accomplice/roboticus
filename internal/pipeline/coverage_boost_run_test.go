// Code organization: test file split from coverage_boost_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"testing"

	"kopos/internal/core"
	"kopos/testutil"
)

// ---------------------------------------------------------------------------
// pipeline.go — Run with streaming mode and unknown inference mode
// ---------------------------------------------------------------------------

func TestPipeline_Run_StreamingMode(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExec{response: "test"},
		Streamer: &testStreamPreparer{},
	})
	cfg := PresetStreaming()
	input := Input{
		Content: "Hello streaming",
		AgentID: "test-agent",
	}
	outcome, err := pipe.Run(context.Background(), cfg, input)
	if err != nil {
		t.Fatalf("Run streaming: %v", err)
	}
	if !outcome.Stream {
		t.Error("should be streaming outcome")
	}
}

func TestPipeline_Run_UnknownInferenceMode(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store, Executor: &stubExec{response: "test"}})
	cfg := PresetAPI()
	cfg.InferenceMode = InferenceMode(99)
	_, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Hello",
		AgentID: "test",
	})
	if err == nil {
		t.Error("unknown inference mode should return error")
	}
}

func TestPipeline_Run_SkillMatch(t *testing.T) {
	store := testutil.TempStore(t)
	// Skill-first dispatch is Operator-only, so the API must be configured at Operator. It used to
	// get there through the claim fallback, which granted the API Operator whatever it shipped at.
	sec := core.DefaultClaimSecurityConfig()
	sec.APIAuthority = core.AuthorityOperator
	pipe := New(PipelineDeps{
		Store: store,
		Skills: &testSkillMatcher{
			result: &SkillDispatch{Outcome: &Outcome{Content: "skill handled it"}},
		},
		SecurityClaimCfg: sec,
	})
	cfg := PresetAPI()
	cfg.SkillFirstEnabled = true
	cfg.AuthorityMode = AuthorityAPIKey

	input := Input{
		Content: "Use my skill",
		AgentID: "test",
	}
	outcome, err := pipe.Run(context.Background(), cfg, input)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if outcome.Content != "skill handled it" {
		t.Errorf("expected skill response, got %q", outcome.Content)
	}
}

type testSkillMatcher struct {
	result *SkillDispatch
}

func (s *testSkillMatcher) TryMatch(_ context.Context, _ *Session, _ string) *SkillDispatch {
	return s.result
}

// ---------------------------------------------------------------------------
// pipeline.go — Run with executor error
// ---------------------------------------------------------------------------

func TestPipeline_Run_ExecutorError(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &errorExec{},
	})
	cfg := PresetAPI()
	_, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Tell me something complex",
		AgentID: "test",
	})
	if err == nil {
		t.Error("executor error should propagate")
	}
}

// ---------------------------------------------------------------------------
// decomposition.go — min function edge cases
// ---------------------------------------------------------------------------

func TestMin_EdgeCases(t *testing.T) {
	// min is only used in decomposition.go; exercise the a < b path.
	if min(5, 10) != 5 {
		t.Error("min(5,10) != 5")
	}
	if min(10, 5) != 5 {
		t.Error("min(10,5) != 5")
	}
	if min(5, 5) != 5 {
		t.Error("min(5,5) != 5")
	}
}

// ---------------------------------------------------------------------------
// guards_quality.go — edge cases for tokenOverlapRatio, commonPrefixRatio
// ---------------------------------------------------------------------------

func TestTokenOverlapRatio_EmptyInputs(t *testing.T) {
	if tokenOverlapRatio("", "hello") != 0 {
		t.Error("empty a should return 0")
	}
	if tokenOverlapRatio("hello", "") != 0 {
		t.Error("empty b should return 0")
	}
}
