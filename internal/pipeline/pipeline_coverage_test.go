package pipeline

import (
	"testing"

	"roboticus/internal/core"
)

// A channel turn with NO claim at all -- distinct from the unknown-sender case in config_test.go,
// which supplies a claim that simply matches nothing. Nil must fall to the least authority rather
// than skipping resolution.
func TestResolveSecurityClaim_Channel_NilClaim(t *testing.T) {
	got := ResolveSecurityClaim(AuthorityChannel, nil, core.DefaultClaimSecurityConfig()).Authority
	if got != core.AuthorityExternal {
		t.Errorf("channel turn with no claim = %v, want external", got)
	}
}

func TestPresetAPI_Coverage(t *testing.T) {
	cfg := PresetAPI()
	if !cfg.InjectionDefense {
		t.Error("should enable injection defense")
	}
	if !cfg.PostTurnIngest {
		t.Error("should enable post-turn ingest")
	}
	if cfg.InferenceMode != InferenceStandard {
		t.Errorf("mode = %v", cfg.InferenceMode)
	}
}

func TestPresetCron_Coverage(t *testing.T) {
	cfg := PresetCron()
	if cfg.SessionResolution != SessionDedicated {
		t.Errorf("session = %v", cfg.SessionResolution)
	}
}

func TestPresetChannel_Coverage(t *testing.T) {
	cfg := PresetChannel("discord")
	if cfg.ChannelLabel != "discord" {
		t.Errorf("label = %s", cfg.ChannelLabel)
	}
}

func TestPresetStreaming_Coverage(t *testing.T) {
	cfg := PresetStreaming()
	if cfg.InferenceMode != InferenceStreaming {
		t.Errorf("mode = %v", cfg.InferenceMode)
	}
}

func TestInferenceMode_Values(t *testing.T) {
	if InferenceStandard == InferenceStreaming {
		t.Error("standard and streaming should differ")
	}
}

func TestSessionResolution_Values(t *testing.T) {
	if SessionFromBody == SessionFromChannel {
		t.Error("should differ")
	}
}
