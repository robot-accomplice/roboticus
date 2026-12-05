package pipeline

import (
	"testing"
	"time"
)

// The Telegram handler (daemon_handlers.go) builds the channel Input with no AgentID, and session
// resolution finds the session by (agent_id, platform:chat) with agent_id ''. The serialization key
// required a non-empty AgentID, so it returned "" and the lock was skipped: two Telegram messages
// sent 10 s apart ran two concurrent pipelines in one session (turns 5b014470 and 6058e2da,
// 2026-12-05 10:24:24 and 10:24:34), both on the one local model slot, each unaware of the other.
// The key must name the same session the resolver will find, whatever the AgentID.
func TestChannelSessionKeyDoesNotNeedAnAgentID(t *testing.T) {
	cfg := PresetChannel("telegram")
	first := pipelineSessionSerializationKey(cfg, Input{Platform: "telegram", ChatID: "8086033392"})
	second := pipelineSessionSerializationKey(cfg, Input{Platform: "telegram", ChatID: "8086033392"})
	if first == "" {
		t.Fatal("a channel turn with no AgentID got no serialization key, so it takes no session lock")
	}
	if first != second {
		t.Fatalf("two turns in one chat got different keys %q and %q", first, second)
	}
	other := pipelineSessionSerializationKey(cfg, Input{Platform: "telegram", ChatID: "42"})
	if other == first {
		t.Fatalf("two different chats share the key %q, so one would block the other", first)
	}
	agent := pipelineSessionSerializationKey(cfg, Input{AgentID: "duncan", Platform: "telegram", ChatID: "8086033392"})
	if agent == first {
		t.Fatalf("an AgentID changes which session resolves, so it must change the key; both are %q", first)
	}
}

// The second turn of one chat must wait for the first. This is the behavior the key exists for.
func TestSecondChannelTurnWaitsForTheFirst(t *testing.T) {
	p := &Pipeline{}
	cfg := PresetChannel("telegram")
	in := Input{Platform: "telegram", ChatID: "8086033392"}

	release := p.acquireSessionSerializationLock(cfg, in)
	acquired := make(chan struct{})
	go func() {
		release2 := p.acquireSessionSerializationLock(cfg, in)
		close(acquired)
		release2()
	}()
	select {
	case <-acquired:
		t.Fatal("the second turn of one chat took the session lock while the first still held it")
	case <-time.After(50 * time.Millisecond):
	}
	release()
	select {
	case <-acquired:
	case <-time.After(time.Second):
		t.Fatal("the second turn never took the lock after the first released it")
	}
}
