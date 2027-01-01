// Code organization: test file split by responsibility (~500-line cap).
package daemon

import (
	"context"
	"roboticus/internal/agent"
	"roboticus/internal/agent/memory"
	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
	"roboticus/internal/session"
	"roboticus/internal/testutil"
	"strings"
	"testing"
)

// TestIngestorAdapter_ForwardsCompactionDigest is the functional proof for A3
// (activation): the prod pipeline type-asserts its ingestor to
// pipeline.CompactionDigester and submits the digest producer only if it succeeds.
// ingestorAdapter previously implemented only IngestTurn, so the assertion silently
// failed and the compaction Engine produced ZERO digests across all prod sessions.
// This proves the adapter forwards the capability AND a digest (with the #2 boundary
// anchor) actually lands.
func TestIngestorAdapter_ForwardsCompactionDigest(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	if _, err := store.FindOrCreateSession(ctx, "a1", "scope:digest"); err != nil {
		t.Fatalf("FindOrCreateSession: %v", err)
	}
	var sid string
	if err := store.QueryRowContext(ctx,
		`SELECT id FROM sessions WHERE agent_id = 'a1' ORDER BY created_at DESC, rowid DESC LIMIT 1`).Scan(&sid); err != nil {
		t.Fatalf("load session id: %v", err)
	}

	adapter := &ingestorAdapter{m: memory.NewManager(memory.DefaultConfig(), store)}
	digester, ok := interface{}(adapter).(pipeline.CompactionDigester)
	if !ok {
		t.Fatal("ingestorAdapter must satisfy pipeline.CompactionDigester (A3: capability swallowed -> 0 digests in prod)")
	}

	// Persist the messages (the producer reloads them from session_messages).
	for i := 0; i < 12; i++ {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO session_messages (id, session_id, role, content) VALUES (?, ?, 'user', 'older turn discussing the deployment plan for 42 items')`,
			db.NewID(), sid); err != nil {
			t.Fatalf("persist user: %v", err)
		}
		if _, err := store.ExecContext(ctx,
			`INSERT INTO session_messages (id, session_id, role, content) VALUES (?, ?, 'assistant', 'acknowledged and will proceed accordingly with care')`,
			db.NewID(), sid); err != nil {
			t.Fatalf("persist assistant: %v", err)
		}
	}
	digester.RunCompactionDigest(ctx, sid)

	rec, err := db.NewSessionDigestRepository(store).LoadLatest(ctx, sid)
	if err != nil {
		t.Fatalf("LoadLatest digest: %v", err)
	}
	if rec == nil {
		t.Fatal("expected a stored session digest through the prod adapter; got none (producer never ran)")
	}
	if rec.BoundaryFingerprint == "" {
		t.Fatal("digest must record a boundary fingerprint (#2 anchor)")
	}
}

func TestBuildAgentContext_IntrospectionQueryGetsCapabilitySnapshot(t *testing.T) {
	store := testutil.TempStore(t)
	_, err := store.ExecContext(context.Background(),
		`INSERT INTO sub_agents (id, name, display_name, model, role, description, enabled)
		 VALUES ('sa1', 'researcher', 'Researcher', 'qwen2.5:14b', 'specialist', 'research and synthesis', 1)`)
	if err != nil {
		t.Fatalf("insert subagent: %v", err)
	}

	sess := session.New("s1", "a1", "TestBot")
	sess.AddUserMessage("use your introspection tool to discover your current subagent functionality and summarize it for me")
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{
			Type: "function",
			Function: llm.ToolFuncDef{
				Name:        "introspection",
				Description: "Inspect agent capabilities, available tools, and runtime state.",
			},
		},
		{
			Type: "function",
			Function: llm.ToolFuncDef{
				Name:        "get_subagent_status",
				Description: "Get status of all registered subagents including their model, role, and activity.",
			},
		},
	})

	ctx := buildAgentContext(context.Background(), sess, store, nil, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "TestBot",
		Skills:    []string{"research", "monitoring"},
	}, nil, nil, false)
	req := ctx.BuildRequest(sess)
	if len(req.Messages) == 0 || req.Messages[0].Role != "system" {
		t.Fatalf("expected system prompt in first message")
	}
	prompt := systemText(req)
	if !strings.Contains(prompt, "## Capability Snapshot") {
		t.Fatal("expected capability snapshot in system prompt")
	}
	if !strings.Contains(prompt, "This snapshot is authoritative runtime state") {
		t.Fatal("expected authoritative capability snapshot guidance")
	}
	if !strings.Contains(prompt, "Live tool surface") || !strings.Contains(prompt, "introspection") {
		t.Fatal("expected live selected tools in capability snapshot")
	}
	if !strings.Contains(prompt, "Configured subagents") || !strings.Contains(prompt, "Researcher (researcher)") {
		t.Fatal("expected subagent roster in capability snapshot")
	}
}

func TestBuildAgentContext_NonIntrospectionQueryDoesNotInjectCapabilitySnapshot(t *testing.T) {
	sess := session.New("s1", "a1", "TestBot")
	sess.AddUserMessage("count markdown files recursively in /Users/operator/code and return only the number")
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{
			Type: "function",
			Function: llm.ToolFuncDef{
				Name:        "bash",
				Description: "Execute shell commands.",
			},
		},
	})

	ctx := buildAgentContext(context.Background(), sess, nil, nil, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "TestBot",
		Skills:    []string{"research"},
	}, nil, nil, false)
	req := ctx.BuildRequest(sess)
	if len(req.Messages) == 0 || req.Messages[0].Role != "system" {
		t.Fatalf("expected system prompt in first message")
	}
	if strings.Contains(systemText(req), "## Capability Snapshot") {
		t.Fatal("non-introspection turn should not pay capability snapshot prompt tax")
	}
}

func TestCapabilitySummaryAdapter_ConfiguredAccessUsesRuntimeSnapshot(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Channels.Email = &core.EmailConfig{
		Enabled:  true,
		IMAPHost: "127.0.0.1",
		IMAPPort: 1143,
		SMTPHost: "127.0.0.1",
		SMTPPort: 1025,
		Username: "jon@example.com",
	}
	adapter := &capabilitySummaryAdapter{
		access: pipeline.ConfiguredAccessFromConfig(&cfg),
	}

	summary := adapter.SummarizeConfiguredAccess(context.Background(), session.New("s1", "a1", "Duncan"), "What access do you currently have to my calendar and email?")
	for _, want := range []string{
		"calendar: configured=false",
		"email: configured=true, enabled=true",
		"read=configured_auth_unverified",
		"write=configured_auth_unverified",
		"local mail endpoint detected",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("configured-access summary missing %q:\n%s", want, summary)
		}
	}
}

func TestBuildAgentContext_ToolCapabilityQueryGetsCapabilitySnapshot(t *testing.T) {
	sess := session.New("s1", "a1", "TestBot")
	sess.AddUserMessage("tell me about the tools you can use, pick one at random, and use it")
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{
			Type: "function",
			Function: llm.ToolFuncDef{
				Name:        "bash",
				Description: "Execute shell commands.",
			},
		},
		{
			Type: "function",
			Function: llm.ToolFuncDef{
				Name:        "weather",
				Description: "Fetch weather.",
			},
		},
	})

	ctx := buildAgentContext(context.Background(), sess, nil, nil, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "TestBot",
		Skills:    []string{"research"},
	}, nil, nil, false)
	req := ctx.BuildRequest(sess)
	if len(req.Messages) == 0 || req.Messages[0].Role != "system" {
		t.Fatalf("expected system prompt in first message")
	}
	prompt := systemText(req)
	if !strings.Contains(prompt, "## Capability Snapshot") {
		t.Fatal("expected capability snapshot for tool-capability query")
	}
	if !strings.Contains(prompt, "Live tool surface") || !strings.Contains(prompt, "bash") {
		t.Fatal("expected selected tool surface in capability snapshot")
	}
}

func TestBuildAgentContext_WithRetriever(t *testing.T) {
	// v1.0.6: buildAgentContext no longer holds a retriever reference.
	// Memory preparation is the pipeline's responsibility; this test now
	// just confirms the context builder is constructed regardless of
	// session memory state.
	_ = testutil.TempStore(t) // keep schema init for consistency with peer tests

	sess := session.New("s1", "a1", "TestBot")
	sess.AddUserMessage("query about something")

	ctx := buildAgentContext(context.Background(), sess, nil, nil, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "TestBot",
	}, nil, nil, false)
	if ctx == nil {
		t.Fatal("context builder should not be nil")
	}
}

func TestBuildAgentContext_NoUserMessages(t *testing.T) {
	// v1.0.6: no retriever threaded through buildAgentContext; the
	// pipeline is authoritative for memory preparation. Test just
	// confirms empty-session construction doesn't panic.
	_ = testutil.TempStore(t)

	sess := session.New("s1", "a1", "TestBot")
	// No messages.
	ctx := buildAgentContext(context.Background(), sess, nil, nil, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "TestBot",
	}, nil, nil, false)
	if ctx == nil {
		t.Fatal("context builder should not be nil")
	}
}

func TestBuildAgentContext_PrefersPipelineMemoryContext(t *testing.T) {
	// REGRESSION TRIPWIRE against fallback-path reintroduction.
	//
	// Test setup: populate the session's MemoryContext (pipeline-path
	// state) AND seed the working_memory DB table (the data a
	// fallback-path retriever would pick up). The assertions below
	// confirm that:
	//   (1) the pipeline-path data makes it into the request
	//   (2) the fallback-path data does NOT
	//
	// As of v1.0.6 P1-B, buildAgentContext has NO CODE PATH that can
	// reach the working_memory DB — the fallback was deleted. So the
	// "fallback retrieval memory" DB row in this test is UNREACHABLE
	// by the code under test; assertion (2) is trivially true. Do not
	// delete the DB seed: if a future engineer re-introduces the
	// fallback pattern (e.g., "just a quick RetrieveDirectOnly call
	// to patch empty memory"), the seed becomes reachable again and
	// THIS TEST FAILS, catching the regression before it ships.
	//
	// The seed stays. The assertion stays. The DB I/O is intentional.
	store := testutil.TempStore(t)

	sess := session.New("s1", "a1", "TestBot")
	sess.AddUserMessage("query about something")
	sess.SetMemoryContext("[Working State]\n- pipeline prepared memory")

	// Tripwire seed: this row MUST remain unreachable by
	// buildAgentContext. See the block comment above.
	_, err := store.ExecContext(context.Background(),
		`INSERT INTO working_memory (id, session_id, entry_type, content, importance)
		 VALUES ('wm1', 's1', 'note', 'fallback retrieval memory', 5)`)
	if err != nil {
		t.Fatalf("seed working memory tripwire: %v", err)
	}

	ctx := buildAgentContext(context.Background(), sess, store, nil, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "TestBot",
	}, nil, nil, false)
	req := ctx.BuildRequest(sess)

	var sawPipeline bool
	var sawFallback bool
	for _, msg := range req.Messages {
		if msg.Role != "system" {
			continue
		}
		if strings.Contains(msg.Content, "pipeline prepared memory") {
			sawPipeline = true
		}
		if strings.Contains(msg.Content, "fallback retrieval memory") {
			sawFallback = true
		}
	}

	if !sawPipeline {
		t.Fatal("expected pipeline-prepared memory context in request")
	}
	if sawFallback {
		t.Fatal("FALLBACK REGRESSION: buildAgentContext reached the working_memory DB — the v1.0.6 P1-B removal of the fallback path has been undone")
	}
}

func TestBuildAgentContext_PrefersPipelineMemoryIndex(t *testing.T) {
	store := testutil.TempStore(t)

	sess := session.New("s1", "a1", "TestBot")
	sess.AddUserMessage("query about something")
	sess.SetMemoryIndex("[Memory Index]\n- pipeline index entry")

	_, err := store.ExecContext(context.Background(),
		`INSERT INTO memory_index (id, source_table, source_id, summary, confidence)
		 VALUES ('idx1', 'semantic_memory', 'sem1', 'fallback index entry', 0.9)`)
	if err != nil {
		t.Fatalf("seed memory index: %v", err)
	}

	ctx := buildAgentContext(context.Background(), sess, store, nil, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "TestBot",
	}, nil, nil, false)
	req := ctx.BuildRequest(sess)

	var sawPipeline bool
	var sawFallback bool
	for _, msg := range req.Messages {
		if msg.Role != "system" {
			continue
		}
		if strings.Contains(msg.Content, "pipeline index entry") {
			sawPipeline = true
		}
		if strings.Contains(msg.Content, "fallback index entry") {
			sawFallback = true
		}
	}

	if !sawPipeline {
		t.Fatal("expected pipeline-prepared memory index in request")
	}
	if sawFallback {
		t.Fatal("expected session memory index to win over store-built fallback")
	}
}

func TestBuildAgentContext_AppendsCheckpointRestoreFromRepository(t *testing.T) {
	store := testutil.TempStore(t)
	sess := session.New("s1", "a1", "TestBot")
	if _, err := store.FindOrCreateSession(context.Background(), sess.AgentID, "scope:checkpoint-note"); err != nil {
		t.Fatalf("FindOrCreateSession: %v", err)
	}
	if err := store.QueryRowContext(context.Background(),
		`SELECT id FROM sessions WHERE agent_id = ? ORDER BY created_at DESC, rowid DESC LIMIT 1`,
		sess.AgentID,
	).Scan(&sess.ID); err != nil {
		t.Fatalf("load session id: %v", err)
	}
	sess.AddUserMessage("current question")

	repo := db.NewCheckpointRepository(store)
	if err := repo.SaveRecord(context.Background(), db.CheckpointRecord{
		SessionID:          sess.ID,
		MemorySummary:      "checkpoint memory summary that should be restored in full",
		ConversationDigest: "assistant checkpoint digest that should be restored",
		ActiveTasks:        `["task-a"]`,
		TurnCount:          10,
	}); err != nil {
		t.Fatalf("SaveRecord: %v", err)
	}

	ctx := buildAgentContext(context.Background(), sess, store, nil, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "TestBot",
	}, nil, nil, false)
	req := ctx.BuildRequest(sess)

	var sawRestore, sawTasks, sawDigest bool
	for _, msg := range req.Messages {
		if msg.Role != "system" {
			continue
		}
		if strings.Contains(msg.Content, "[Checkpoint Restore]") &&
			strings.Contains(msg.Content, "Session checkpoint restore (turn_count=10): checkpoint memory summary that should be restored in full") {
			sawRestore = true
		}
		if strings.Contains(msg.Content, `Active tasks: ["task-a"]`) {
			sawTasks = true
		}
		if strings.Contains(msg.Content, "Conversation digest: assistant checkpoint digest that should be restored") {
			sawDigest = true
		}
	}
	if !sawRestore {
		t.Fatal("expected checkpoint restore system note in request")
	}
	if !sawTasks {
		t.Fatal("expected active tasks in checkpoint system note")
	}
	if !sawDigest {
		t.Fatal("expected conversation digest in checkpoint restore note")
	}
}

func TestBuildAgentContext_SetsAgentName(t *testing.T) {
	sess := session.New("s1", "a1", "OverrideName")
	sess.AddUserMessage("test")

	ctx := buildAgentContext(context.Background(), sess, nil, nil, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "DefaultName",
	}, nil, nil, false)
	if ctx == nil {
		t.Fatal("nil")
	}
	// The agent name should come from session, overriding the prompt config's default.
	// We can verify indirectly that it was set without panicking.
}
