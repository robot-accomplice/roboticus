package pipeline

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"roboticus/internal/db"
)

// The Telegram handler (daemon_handlers.go) builds the channel Input with no AgentID, and session
// resolution finds the session by (agent_id, platform:chat) with an empty agent_id. The serialization key
// required a non-empty AgentID, so it returned "" and the lock was skipped: two Telegram messages
// sent 10 s apart ran two concurrent pipelines in one session (turns 5b014470 and 6058e2da,
// 2026-12-05 10:24:24 and 10:24:34), both on the one local model slot, each unaware of the other.
// The key must name the same session the resolver will find, whatever the AgentID.
func TestChannelSessionKeyDoesNotNeedAnAgentID(t *testing.T) {
	cfg := PresetChannel("telegram")
	first := pipelineSessionSerializationKey(cfg, Input{Platform: "telegram", ChatID: "1001"})
	second := pipelineSessionSerializationKey(cfg, Input{Platform: "telegram", ChatID: "1001"})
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
	agent := pipelineSessionSerializationKey(cfg, Input{AgentID: "agent-1", Platform: "telegram", ChatID: "1001"})
	if agent == first {
		t.Fatalf("an AgentID changes which session resolves, so it must change the key; both are %q", first)
	}
}

// The second turn of one chat must wait for the first. This is the behavior the key exists for.
func TestSecondChannelTurnWaitsForTheFirst(t *testing.T) {
	p := &Pipeline{}
	cfg := PresetChannel("telegram")
	in := Input{Platform: "telegram", ChatID: "1001"}

	_, release := p.acquireSessionSerializationLock(context.Background(), cfg, in)
	acquired := make(chan struct{})
	go func() {
		_, release2 := p.acquireSessionSerializationLock(context.Background(), cfg, in)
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

// A Telegram turn (SessionFromChannel) and an API turn (SessionFromBody) targeting the same
// active session_id must serialize rather than running concurrently on the same session history
// and local model slot (observed on session d433f613, turns 2be9e37c and 75a44748).
func TestChannelAndAPITurnsOnSameSessionSerialize(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	const sessID = "sess-shared-tg-api"
	if _, err := store.ExecContext(
		context.Background(),
		`INSERT INTO sessions (id, agent_id, scope_key, status) VALUES (?, '', 'telegram:1001', 'active')`,
		sessID,
	); err != nil {
		t.Fatalf("insert session: %v", err)
	}

	p := &Pipeline{store: store}
	chCfg := PresetChannel("telegram")
	chIn := Input{Platform: "telegram", ChatID: "1001"}
	apiCfg := PresetAPI()
	apiIn := Input{SessionID: sessID}

	// Direction 1: Channel turn holds lock; API turn targeting the same session_id must wait.
	heldID, releaseCh := p.acquireSessionSerializationLock(context.Background(), chCfg, chIn)
	if heldID != sessID {
		t.Fatalf("channel heldSessionID = %q, want %q", heldID, sessID)
	}
	apiAcquired := make(chan struct{})
	go func() {
		_, releaseAPI := p.acquireSessionSerializationLock(context.Background(), apiCfg, apiIn)
		close(apiAcquired)
		releaseAPI()
	}()
	select {
	case <-apiAcquired:
		t.Fatal("API turn acquired session lock while Telegram turn on the same session still held it")
	case <-time.After(50 * time.Millisecond):
	}
	releaseCh()
	select {
	case <-apiAcquired:
	case <-time.After(time.Second):
		t.Fatal("API turn never acquired session lock after Telegram turn released it")
	}

	// Direction 2: API turn holds lock; Telegram turn on the same chat must wait before reading history.
	_, releaseAPI := p.acquireSessionSerializationLock(context.Background(), apiCfg, apiIn)
	chAcquired := make(chan struct{})
	go func() {
		_, releaseCh2 := p.acquireSessionSerializationLock(context.Background(), chCfg, chIn)
		close(chAcquired)
		releaseCh2()
	}()
	select {
	case <-chAcquired:
		t.Fatal("Telegram turn acquired session lock while API turn on the same session still held it")
	case <-time.After(50 * time.Millisecond):
	}
	releaseAPI()
	select {
	case <-chAcquired:
	case <-time.After(time.Second):
		t.Fatal("Telegram turn never acquired session lock after API turn released it")
	}
}
