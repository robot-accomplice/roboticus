package daemon

import (
	"testing"

	"roboticus/internal/core"
)

func TestListenConfig_EffectiveNoReasoningDefaultsTrueAndRespectsOverride(t *testing.T) {
	var zero core.ListenConfig
	if !zero.EffectiveNoReasoning() {
		t.Fatalf("unset listen.no_reasoning must default to true for fast voice replies")
	}

	off := false
	if (core.ListenConfig{NoReasoning: &off}).EffectiveNoReasoning() {
		t.Fatalf("explicit listen.no_reasoning = false must allow full reasoning")
	}

	on := true
	if !(core.ListenConfig{NoReasoning: &on}).EffectiveNoReasoning() {
		t.Fatalf("explicit listen.no_reasoning = true must suppress reasoning")
	}
}
