// Code organization: test file split from coverage_boost_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/testutil"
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
	pipe := New(PipelineDeps{
		Store: store,
		Skills: &testSkillMatcher{
			result: &SkillDispatch{Outcome: &Outcome{Content: "skill handled it"}},
		},
	})
	cfg := PresetAPI()
	cfg.SkillFirstEnabled = true
	cfg.AuthorityMode = AuthorityAPIKey // resolves to creator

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

func TestCommonPrefixRatio_EmptyInputs(t *testing.T) {
	if commonPrefixRatio("", "hello") != 0 {
		t.Error("empty a should return 0")
	}
	if commonPrefixRatio("hello", "") != 0 {
		t.Error("empty b should return 0")
	}
	if commonPrefixRatio("", "") != 0 {
		t.Error("both empty should return 0")
	}
}

// ---------------------------------------------------------------------------
// guards_truthfulness.go — PersonalityIntegrityGuard.CheckWithContext
// ---------------------------------------------------------------------------

func TestPersonalityIntegrityGuard_CheckWithContext(t *testing.T) {
	g := &PersonalityIntegrityGuard{}
	ctx := &GuardContext{}
	result := g.CheckWithContext("Normal response about coding", ctx)
	if !result.Passed {
		t.Error("normal response should pass")
	}

	result = g.CheckWithContext("As an AI developed by OpenAI, I can help", ctx)
	if result.Passed {
		t.Error("foreign identity should be caught by Check, forwarded by CheckWithContext")
	}
}

// ---------------------------------------------------------------------------
// config.go — ResolveAuthority with claim
// ---------------------------------------------------------------------------

func TestResolveAuthority_WithClaim_Allowlisted(t *testing.T) {
	// Allowlisted → Peer (DefaultClaimSecurityConfig.AllowlistAuthority)
	claim := &ChannelClaimContext{
		SenderID:            "user123",
		SenderInAllowlist:   true,
		AllowlistConfigured: true,
	}
	got := ResolveAuthority(AuthorityChannel, claim)
	if got != core.AuthorityPeer {
		t.Errorf("allowlisted sender = %v, want peer", got)
	}
}

func TestResolveAuthority_WithClaim_TrustedSender(t *testing.T) {
	// Trusted sender → Operator (DefaultClaimSecurityConfig.TrustedAuthority)
	claim := &ChannelClaimContext{
		SenderID:         "user456",
		TrustedSenderIDs: []string{"user456"},
	}
	got := ResolveAuthority(AuthorityChannel, claim)
	if got != core.AuthorityOperator {
		t.Errorf("trusted sender = %v, want creator", got)
	}
}

func TestResolveAuthority_WithClaim_Untrusted(t *testing.T) {
	claim := &ChannelClaimContext{
		SenderID: "unknown",
	}
	got := ResolveAuthority(AuthorityChannel, claim)
	if got != core.AuthorityExternal {
		t.Errorf("untrusted sender = %v, want external", got)
	}
}

func TestResolveAuthority_SelfGen(t *testing.T) {
	got := ResolveAuthority(AuthoritySelfGen, nil)
	if got != core.AuthoritySelfGenerated {
		t.Errorf("SelfGen = %v, want self_generated", got)
	}
}
