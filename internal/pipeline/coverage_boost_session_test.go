// Code organization: test file split from coverage_boost_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"errors"
	"testing"

	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/pipeline/grounding"
	"kopos/testutil"
)

// ---------------------------------------------------------------------------
// pipeline_stages.go — session resolution, shortcuts, followup expansion
// ---------------------------------------------------------------------------

func TestResolveSession_SessionFromBody_NewSession(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	ctx := context.Background()

	// No SessionID provided => creates new session.
	sess, err := pipe.resolveSession(ctx, Config{SessionResolution: SessionFromBody}, Input{
		AgentID:  "a1",
		Platform: "test",
	})
	if err != nil {
		t.Fatalf("resolveSession: %v", err)
	}
	if sess == nil || sess.ID == "" {
		t.Fatal("session should be created")
	}
}

func TestResolveSession_PropagatesWorkspaceAndAllowedPaths(t *testing.T) {
	store := testutil.TempStore(t)
	allowed := []string{"/opt/vault", "/data/shared"}
	pipe := New(PipelineDeps{
		Store:        store,
		Workspace:    "/home/agent/workspace",
		AllowedPaths: allowed,
	})
	ctx := context.Background()

	// New session should inherit workspace + allowed paths from pipeline.
	sess, err := pipe.resolveSession(ctx, Config{SessionResolution: SessionFromBody}, Input{
		AgentID:  "a1",
		Platform: "test",
	})
	if err != nil {
		t.Fatalf("resolveSession: %v", err)
	}
	if sess.Workspace != "/home/agent/workspace" {
		t.Errorf("workspace = %q, want /home/agent/workspace", sess.Workspace)
	}
	if len(sess.AllowedPaths) != 2 || sess.AllowedPaths[0] != "/opt/vault" {
		t.Errorf("AllowedPaths = %v, want [/opt/vault /data/shared]", sess.AllowedPaths)
	}
}

func TestResolveSession_SessionFromBody_ExistingSession(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	ctx := context.Background()

	// Pre-create a session.
	sessID := db.NewID()
	_, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES (?, ?, ?)`,
		sessID, "a1", "test:"+sessID)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}

	// Provide existing SessionID.
	sess, err := pipe.resolveSession(ctx, Config{SessionResolution: SessionFromBody}, Input{
		SessionID: sessID,
		AgentID:   "a1",
		Platform:  "test",
	})
	if err != nil {
		t.Fatalf("resolveSession: %v", err)
	}
	if sess.ID != sessID {
		t.Errorf("session ID = %s, want %s", sess.ID, sessID)
	}
}

func TestResolveSession_SessionFromBody_MissingSession(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	ctx := context.Background()

	_, err := pipe.resolveSession(ctx, Config{SessionResolution: SessionFromBody}, Input{
		SessionID: "missing-session-id",
		AgentID:   "a1",
		Platform:  "test",
	})
	if err == nil {
		t.Fatal("expected missing session to fail")
	}
	if !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestResolveSession_SessionDedicated(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	ctx := context.Background()

	sess, err := pipe.resolveSession(ctx, Config{SessionResolution: SessionDedicated}, Input{
		AgentID:  "a1",
		Platform: "test",
	})
	if err != nil {
		t.Fatalf("resolveSession: %v", err)
	}
	if sess == nil {
		t.Fatal("should create dedicated session")
	}
}

func TestResolveSession_SessionFromChannel(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	ctx := context.Background()

	// First call: no existing session => creates one.
	sess1, err := pipe.resolveSession(ctx, Config{SessionResolution: SessionFromChannel}, Input{
		AgentID:  "a1",
		Platform: "discord",
		ChatID:   "ch123",
	})
	if err != nil {
		t.Fatalf("resolveSession (new): %v", err)
	}
	if sess1 == nil {
		t.Fatal("should create channel session")
	}

	// Second call: same channel => reuse session.
	sess2, err := pipe.resolveSession(ctx, Config{SessionResolution: SessionFromChannel}, Input{
		AgentID:  "a1",
		Platform: "discord",
		ChatID:   "ch123",
	})
	if err != nil {
		t.Fatalf("resolveSession (reuse): %v", err)
	}
	if sess2.ID != sess1.ID {
		t.Errorf("should reuse session: got %s, want %s", sess2.ID, sess1.ID)
	}
}

func TestResolveSession_UnknownMode(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	_, err := pipe.resolveSession(context.Background(), Config{SessionResolution: SessionResolutionMode(99)}, Input{})
	if err == nil {
		t.Error("unknown mode should return error")
	}
}

func TestLoadSession_WithMessages(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	ctx := context.Background()

	sessID := db.NewID()
	_, _ = store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES (?, ?, ?)`,
		sessID, "a1", "test:"+sessID)
	_, _ = store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content) VALUES (?, ?, 'user', ?)`,
		db.NewID(), sessID, "Hello")
	_, _ = store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content) VALUES (?, ?, 'assistant', ?)`,
		db.NewID(), sessID, "Hi there")
	_, _ = store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content) VALUES (?, ?, 'system', ?)`,
		db.NewID(), sessID, "System prompt")

	sess, err := pipe.loadSession(ctx, Input{SessionID: sessID, AgentID: "a1", AgentName: "Bot"})
	if err != nil {
		t.Fatalf("loadSession: %v", err)
	}
	if sess.MessageCount() != 3 {
		t.Errorf("message count = %d, want 3", sess.MessageCount())
	}
}

func TestLoadSessionByID(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	ctx := context.Background()

	sessID := db.NewID()
	_, _ = store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES (?, ?, ?)`,
		sessID, "a1", "test:"+sessID)

	sess, err := pipe.loadSessionByID(ctx, sessID, Input{AgentID: "a1", AgentName: "Bot"})
	if err != nil {
		t.Fatalf("loadSessionByID: %v", err)
	}
	if sess.ID != sessID {
		t.Errorf("session ID = %s, want %s", sess.ID, sessID)
	}
}

func TestCreateSessionWithScope(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	ctx := context.Background()

	sess, err := pipe.createSessionWithScope(ctx, Input{AgentID: "a1", AgentName: "Bot"}, "discord:ch123")
	if err != nil {
		t.Fatalf("createSessionWithScope: %v", err)
	}
	if sess == nil || sess.ID == "" {
		t.Fatal("should create session")
	}
}

func TestExpandShortFollowup_Short(t *testing.T) {
	pipe := &Pipeline{}
	sess := NewSession("s1", "a1", "Bot")
	sess.AddUserMessage("What is Go?")
	sess.AddAssistantMessage("Go is a programming language.", nil)

	got := pipe.expandShortFollowup(sess, "ok")
	if got == "ok" {
		t.Error("short followup should be expanded when prior context exists")
	}
}

func TestExpandShortFollowup_Long(t *testing.T) {
	pipe := &Pipeline{}
	sess := NewSession("s1", "a1", "Bot")
	got := pipe.expandShortFollowup(sess, "This is a much longer message that should not be expanded")
	if got != "This is a much longer message that should not be expanded" {
		t.Error("long message should not be expanded")
	}
}

func TestExpandShortFollowup_NoPrior(t *testing.T) {
	pipe := &Pipeline{}
	sess := NewSession("s1", "a1", "Bot")
	got := pipe.expandShortFollowup(sess, "ok")
	// No prior assistant content, TurnCount() is 0 => no expansion.
	if got != "ok" {
		t.Errorf("should not expand when no turns, got %q", got)
	}
}

func TestExpandShortFollowup_LongPriorTruncated(t *testing.T) {
	pipe := &Pipeline{}
	sess := NewSession("s1", "a1", "Bot")
	sess.AddUserMessage("test")
	// Build a prior message longer than 200 chars.
	longPrior := ""
	for len(longPrior) < 250 {
		longPrior += "abcdefghijklmnop "
	}
	sess.AddAssistantMessage(longPrior, nil)

	got := pipe.expandShortFollowup(sess, "yes")
	if got == "yes" {
		t.Error("should expand short followup with truncated prior")
	}
}

func TestTryShortcut_WhoAreYou(t *testing.T) {
	pipe := &Pipeline{}
	sess := NewSession("s1", "a1", "TestBot")

	for _, input := range []string{"who are you", "who are you?", "what are you?"} {
		result := pipe.tryShortcut(context.Background(), sess, input, false, "test")
		if result != nil {
			t.Errorf("tryShortcut(%q) should not match disabled canned shortcut", input)
		}
	}
}

func TestTryShortcut_Acknowledgments(t *testing.T) {
	pipe := &Pipeline{}
	sess := NewSession("s1", "a1", "Bot")

	acks := []string{"ok", "okay", "thanks", "thank you", "got it", "understood", "k", "ty"}
	for _, ack := range acks {
		result := pipe.tryShortcut(context.Background(), sess, ack, false, "test")
		if result != nil {
			t.Errorf("tryShortcut(%q) should not match disabled acknowledgement shortcut", ack)
		}
	}
}

func TestTryShortcut_Help(t *testing.T) {
	pipe := &Pipeline{}
	sess := NewSession("s1", "a1", "Bot")

	for _, h := range []string{"help", "/help"} {
		result := pipe.tryShortcut(context.Background(), sess, h, false, "test")
		if result != nil {
			t.Errorf("tryShortcut(%q) should not match disabled help shortcut", h)
		}
	}
}

type stubCapabilitySummarizer struct {
	summary string
}

func (s stubCapabilitySummarizer) Summarize(_ context.Context, _ *Session, _ string) string {
	return s.summary
}

type stubConfiguredAccessSummarizer struct {
	summary string
}

func (s stubConfiguredAccessSummarizer) SummarizeConfiguredAccess(_ context.Context, _ *Session, _ string) string {
	return s.summary
}

func TestTryShortcut_IntrospectionRoutesToModel(t *testing.T) {
	// Intent: introspection/capability questions are no longer answered by a
	// shortcut that dumps runtime-owned scaffolding verbatim. Even with a
	// capability summarizer wired, tryShortcut must return nil so the turn is
	// grounded in the model prompt and answered by the model in platform voice.
	pipe := &Pipeline{grounding: grounding.Seams{Capabilities: stubCapabilitySummarizer{summary: "Enabled subagents: researcher\nLive tool surface: introspection, get_subagent_status"}}}
	sess := NewSession("s1", "a1", "Bot")

	result := pipe.tryShortcut(context.Background(), sess, "use your introspection tool to discover your current subagent functionality and summarize it for me", false, "test")
	if result != nil {
		t.Fatalf("introspection query must route to the grounded model, got shortcut content: %q", result.Content)
	}
}

func TestTryShortcut_ConfiguredAccessRoutesToModel(t *testing.T) {
	// Intent: configured-access questions are grounded in the model prompt, not
	// short-circuited with the verbatim authoritative-state snapshot (which is
	// model-facing scaffolding and leaked to the user). tryShortcut returns nil.
	pipe := &Pipeline{
		grounding: grounding.Seams{
			Capabilities:     stubCapabilitySummarizer{summary: "generic capability summary"},
			ConfiguredAccess: stubConfiguredAccessSummarizer{summary: "Configured access snapshot\n- email: configured=false"},
		},
	}
	sess := NewSession("s1", "a1", "Bot")

	result := pipe.tryShortcut(context.Background(), sess, "What access do you currently have to my calendar and email?", false, "test")
	if result != nil {
		t.Fatalf("configured-access query must route to the grounded model, got shortcut content: %q", result.Content)
	}
}

func TestTryShortcut_NoMatch(t *testing.T) {
	pipe := &Pipeline{}
	sess := NewSession("s1", "a1", "Bot")

	result := pipe.tryShortcut(context.Background(), sess, "Tell me about quantum physics", false, "test")
	if result != nil {
		t.Error("should not match non-shortcut")
	}
}

// A turn that cannot read its history must fail, not answer as if the
// conversation were new (KOP-438).
func TestLoadSession_HistoryLoadFailureFailsTheTurn(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	ctx := context.Background()

	sessID := db.NewID()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES (?, ?, ?)`,
		sessID, "a1", "test:"+sessID); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if _, err := store.ExecContext(ctx, `DROP TABLE session_messages`); err != nil {
		t.Fatalf("drop session_messages: %v", err)
	}

	sess, err := pipe.loadSession(ctx, Input{SessionID: sessID, AgentID: "a1", AgentName: "Bot"})
	if err == nil {
		t.Fatalf("loadSession returned a session with %d messages and no error; the turn would run without its history", sess.MessageCount())
	}
	if !errors.Is(err, core.ErrDatabase) {
		t.Errorf("error = %v, want core.ErrDatabase", err)
	}
}
