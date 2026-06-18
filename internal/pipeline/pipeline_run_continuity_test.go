// Code organization: test file split from pipeline_run_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/testutil"
)

func TestRetryPolicy_DoesNotSuppressFinalAnswerScaffoldAfterToolProgress(t *testing.T) {
	session := NewSession("s1", "duncan", "Duncan")
	exec := &sequencedExecutor{responses: []string{
		`Assistant content: The observed title of the webpage at 'https://example.com' is "Example Domain".

Finalization complete in post-observation reflection mode.
internal prompt boundary markers`,
		`Assistant content: The observed title of the webpage at 'https://example.com' is "Example Domain".

Finalization complete in post-observation reflection mode.
internal prompt boundary markers`,
	}}
	policy := DefaultRetryPolicy()
	policy.MaxRetries = 1
	policy.ErrorOnExhaust = false

	run, err := retryWithGuardsDetailed(context.Background(), exec, session, NewDefaultGuardRegistry().Chain(GuardSetFull), policy, func() *GuardContext {
		return &GuardContext{
			ToolResults: []ToolResultEntry{{
				ToolName: "browser_navigate",
				Output:   "Page Title: Example Domain",
			}},
		}
	}, decideGuardRetryAfterProgress, nil, nil, nil)
	if err != nil {
		t.Fatalf("retryWithGuardsDetailed returned error: %v", err)
	}
	if run.RetrySuppressed {
		t.Fatalf("internal scaffold leak was suppressed as narrative-only: %s", run.RetrySuppressReason)
	}
	if !run.GuardRetried {
		t.Fatal("expected central guard retry for final-answer scaffold leak")
	}
	if !run.FinalGuardResult.RetryRequested {
		t.Fatal("expected final guard result to remain retry-requested after exhausted scaffold leak")
	}
	if !guardExhaustionMustFailClosed(run.FinalGuardResult.Violations) {
		t.Fatalf("final violations should fail closed: %#v", run.FinalGuardResult.Violations)
	}
}

func TestPipeline_FailsClosedAfterRepeatedPseudoToolXML(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &sequencedExecutor{responses: []string{
		`<get_runtime_context><path>.</path></get_runtime_context>`,
		`<list_files><path>.</path></list_files>`,
		`<get_runtime_context><path>.</path></get_runtime_context>`,
	}}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	cfg := PresetAPI()

	out, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Use available tools to inspect the workspace.",
		AgentID: "duncan",
	})
	if err != nil {
		t.Fatalf("pipeline returned error instead of user-visible fail-closed outcome: %v", err)
	}
	if !strings.Contains(strings.ToLower(out.Content), "internal") {
		t.Fatalf("fail-closed outcome should explain internal protocol failure, got %q", out.Content)
	}
	if strings.Contains(out.Content, "<get_runtime_context") || strings.Contains(out.Content, "<list_files") {
		t.Fatalf("pipeline leaked raw pseudo-tool XML: %q", out.Content)
	}
}

func TestPipeline_WebEvidenceRequiredBlocksAfterRepeatedNoToolAnswer(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &sequencedExecutor{responses: []string{
		"I can't browse web pages from here.",
		"I still cannot access the public web in this environment.",
		"Based on general information, example.com is a placeholder domain.",
	}}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	pipe.pruner = &countingPolicyPruner{
		fn: func(_ context.Context, _ *Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "web_search"}}}, agenttools.ToolSearchStats{
				CandidatesSelected: 1,
				EmbeddingStatus:    "ok",
			}, nil
		},
	}
	cfg := PresetAPI()

	out, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Use any available browser or web tools to open https://example.com and tell me whether this runtime can browse the page.",
		AgentID: "duncan",
	})
	if err != nil {
		t.Fatalf("pipeline run failed: %v", err)
	}
	lower := strings.ToLower(out.Content)
	for _, want := range []string{
		"couldn't read the source(s) you referenced",
		"confirm or re-share",
		"https://example.com",
	} {
		if !strings.Contains(lower, want) {
			t.Fatalf("output missing %q: %q", want, out.Content)
		}
	}
	if exec.calls != 3 {
		t.Fatalf("executor calls = %d, want bounded guard attempts only", exec.calls)
	}
}

func TestPipeline_WebEvidenceIgnoredAfterSuccessfulReadRecoversFromEvidenceWithoutRetry(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &executionNoteCaptureExecutor{
		responses: []string{
			"The wttr.in request did not return usable weather data for Meyrin.",
			"The wttr.in source was checked, but weather in Meyrin could not be retrieved.",
			"No current weather info returned for Meyrin.",
		},
		toolResultsBy: [][]ToolResultEntry{{
			{
				ToolName: "http_fetch",
				Output: "URL: https://wttr.in/Meyrin,Switzerland?format=%C+%t+%w+%h\n" +
					"Overcast  +21°C ↙10km/h 54%",
			},
		}},
	}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	pipe.pruner = &countingPolicyPruner{
		fn: func(_ context.Context, _ *Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}}}, agenttools.ToolSearchStats{
				CandidatesSelected: 1,
				EmbeddingStatus:    "ok",
			}, nil
		},
	}
	cfg := PresetAPI()

	out, err := pipe.Run(context.Background(), cfg, Input{
		Content: "What is the current weather in Meyrin, Switzerland?",
		AgentID: "duncan",
	})
	if err != nil {
		t.Fatalf("pipeline run failed: %v", err)
	}
	// Grounded in the fetched values, without internal "Source evidence" scaffolding.
	for _, want := range []string{"Overcast", "+21°C"} {
		if !strings.Contains(out.Content, want) {
			t.Fatalf("output missing %q: %q", want, out.Content)
		}
	}
	if strings.Contains(out.Content, "Source evidence") {
		t.Fatalf("recovered answer must not ship internal Source-evidence scaffolding: %q", out.Content)
	}
	if strings.Contains(strings.ToLower(out.Content), "could not be retrieved") ||
		strings.Contains(strings.ToLower(out.Content), "did not return usable") {
		t.Fatalf("output preserved contradicted model answer instead of observed evidence: %q", out.Content)
	}
	if exec.calls != 1 {
		t.Fatalf("executor calls = %d, want deterministic recovery from observed web evidence without guard retries", exec.calls)
	}
}

func TestPipeline_StatusOnlyWebEvidencePreservesUsefulFinalAnswer(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &executionNoteCaptureExecutor{
		responses: []string{
			"Let me check what route that resolves to.",
			"I could not retrieve route-specific details from the link you provided. For a same-day motorcycle trip, I would check weather, daylight, road closures, fuel stops, and whether the route includes high passes before deciding.",
		},
		toolResultsBy: [][]ToolResultEntry{{
			{
				ToolName: "http_fetch",
				Output:   "URL: https://apis.google.com\nHTTP/1.1 200 OK",
			},
		}},
	}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	pipe.pruner = &countingPolicyPruner{
		fn: func(_ context.Context, _ *Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}}}, agenttools.ToolSearchStats{
				CandidatesSelected: 1,
				EmbeddingStatus:    "ok",
			}, nil
		},
	}
	cfg := PresetAPI()

	out, err := pipe.Run(context.Background(), cfg, Input{
		Content: "I'm thinking about taking this trip on my motorcycle at some point today: https://maps.app.goo.gl/8jfsTisSnqoueth68\n\nwhat do you think?",
		AgentID: "duncan",
	})
	if err != nil {
		t.Fatalf("pipeline run failed: %v", err)
	}
	for _, want := range []string{"could not retrieve route-specific details", "motorcycle trip", "road closures"} {
		if !strings.Contains(out.Content, want) {
			t.Fatalf("output missing %q: %q", want, out.Content)
		}
	}
	for _, forbidden := range []string{"Observed web evidence", "apis.google.com", "HTTP/1.1 200 OK"} {
		if strings.Contains(out.Content, forbidden) {
			t.Fatalf("status-only web evidence leaked into final answer: %q", out.Content)
		}
	}
	if exec.calls != 2 {
		t.Fatalf("executor calls = %d, want one bounded retry for missing value-bearing web evidence", exec.calls)
	}
}

func TestPipeline_LoadSessionUsesRecentTailForPendingActionContinuity(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &executionNoteCaptureExecutor{responses: []string{
		"I reviewed the architecture documentation against the code implementation.",
	}}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	ctx := context.Background()
	cfg := PresetAPI()
	cfg.ShortFollowupExpansion = true

	sessID := db.NewID()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status) VALUES (?, ?, ?, 'active')`,
		sessID, "duncan", "test:"+sessID,
	); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	for i := 0; i < 55; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		if _, err := store.ExecContext(ctx,
			`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, ?, ?, datetime('now', ? || ' seconds'))`,
			db.NewID(), sessID, role, "old filler message", -120+i,
		); err != nil {
			t.Fatalf("insert filler message %d: %v", i, err)
		}
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, 'user', ?, datetime('now', '-2 seconds'))`,
		db.NewID(), sessID, "Please review all subdirectories and compare architecture docs with code.",
	); err != nil {
		t.Fatalf("insert user task: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, 'assistant', ?, datetime('now', '-1 seconds'))`,
		db.NewID(), sessID, `I located ARCHITECTURE.md and architecture_rules.md.

Next Steps:
1. Read ARCHITECTURE.md and architecture_rules.md.
2. Review the implementation under cmd/ and internal/.
3. Summarize alignment between the documentation and code.

If you'd like me to proceed with reviewing the architecture documentation in detail and comparing it to the implementation in the code, please confirm!`,
	); err != nil {
		t.Fatalf("insert pending assistant action: %v", err)
	}

	_, err := pipe.Run(ctx, cfg, Input{
		SessionID: sessID,
		Content:   "confirme",
		AgentID:   "duncan",
		AgentName: "Duncan",
	})
	if err != nil {
		t.Fatalf("follow-up run failed: %v", err)
	}

	if len(exec.notes) < 1 {
		t.Fatalf("executor notes = %d, want at least 1: %#v", len(exec.notes), exec.notes)
	}
	note := strings.ToLower(exec.notes[0])
	for _, want := range []string{
		"current-turn continuation context",
		"read architecture.md",
		"review the implementation under cmd/ and internal/",
		"operator follow-up: confirme",
	} {
		if !strings.Contains(note, want) {
			t.Fatalf("recent pending-action note missing %q: %q", want, exec.notes[0])
		}
	}
}

func TestPipeline_LightweightTurnStillReceivesActiveWorkingMemory(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &memoryContextCaptureExecutor{}
	pipe := New(PipelineDeps{
		Store:     store,
		Executor:  exec,
		Retriever: &stubRetriever{active: "[Active Memory]\n\n[Working State]\n- Current topic: arithmetic validation"},
	})
	cfg := PresetAPI()

	_, err := pipe.Run(context.Background(), cfg, Input{
		Content: "What is 2+2?",
		AgentID: "duncan",
	})
	if err != nil {
		t.Fatalf("pipeline run failed: %v", err)
	}
	if len(exec.memoryContexts) != 1 {
		t.Fatalf("captured %d memory contexts, want 1", len(exec.memoryContexts))
	}
	if !strings.Contains(exec.memoryContexts[0], "Current topic: arithmetic validation") {
		t.Fatalf("lightweight turn did not receive active working memory: %q", exec.memoryContexts[0])
	}
}

func TestLoadSessionPreservesPersistedTopicTags(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	ctx := context.Background()

	sessionID := "topic-session"
	if _, err := store.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, status) VALUES (?, 'duncan', 'active')`, sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content, topic_tag)
		 VALUES ('m1', ?, 'user', 'original topic', 'topic-1'),
		        ('m2', ?, 'assistant', 'original answer', 'topic-1'),
		        ('m3', ?, 'user', 'interruption', 'topic-2')`,
		sessionID, sessionID, sessionID); err != nil {
		t.Fatal(err)
	}

	sess, err := pipe.loadSession(ctx, Input{SessionID: sessionID, AgentID: "duncan", AgentName: "Duncan"})
	if err != nil {
		t.Fatal(err)
	}
	msgs := sess.Messages()
	if len(msgs) != 3 {
		t.Fatalf("messages = %d, want 3", len(msgs))
	}
	if msgs[0].TopicTag != "topic-1" || msgs[1].TopicTag != "topic-1" || msgs[2].TopicTag != "topic-2" {
		t.Fatalf("topic tags not preserved: %#v", msgs)
	}
}

func TestLoadSessionRestoresRecentInspectionRootFromDurableToolEvidence(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("repo root: %v", err)
	}
	workspace := filepath.Join(repoRoot, ".roboticus-test-workspace")
	docsRoot := filepath.Join(repoRoot, "docs")
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:        store,
		Workspace:    workspace,
		AllowedPaths: []string{repoRoot},
	})
	ctx := context.Background()

	sessionID := "durable-inspection-root-session"
	turnID := "durable-inspection-root-turn"
	if _, err := store.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, status) VALUES (?, 'duncan', 'active')`, sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx, `INSERT INTO turns (id, session_id) VALUES (?, ?)`, turnID, sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status)
		 VALUES (?, ?, 'glob_files', ?, 'docs/architecture-gap-report.md', 'success')`,
		"durable-inspection-root-call",
		turnID,
		mustJSON(map[string]string{"path": docsRoot, "pattern": "**/*roadmap*"}),
	); err != nil {
		t.Fatal(err)
	}

	sess, err := pipe.loadSession(ctx, Input{SessionID: sessionID, AgentID: "duncan", AgentName: "Duncan"})
	if err != nil {
		t.Fatal(err)
	}
	roots := sess.InspectionTargetRoots()
	if len(roots) != 1 || roots[0] != docsRoot {
		t.Fatalf("inspection roots = %v, want durable docs root", roots)
	}
	if !strings.Contains(sess.InspectionTargetSummary(), docsRoot) {
		t.Fatalf("inspection summary = %q, want durable docs root", sess.InspectionTargetSummary())
	}
}

func TestDeriveTopicTagContinuationUsesMostRecentTopic(t *testing.T) {
	pipe := New(PipelineDeps{Store: testutil.TempStore(t)})
	sess := &Session{ID: "topic-derive-session", AgentID: "duncan", AgentName: "Duncan"}
	sess.AddUserMessageWithTopic("Pause that topic and count markdown files under docs.", "topic-2")

	tag := pipe.deriveTopicTag(sess, "Count: 38 markdown files under docs.")
	if tag != "topic-2" {
		t.Fatalf("continuation tag = %q, want topic-2", tag)
	}
}

func TestPipeline_Run_Shortcut(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "normal inference"},
	})
	cfg := PresetAPI()

	input := Input{
		Content: "ok",
		AgentID: "test",
	}
	outcome, err := pipe.Run(context.Background(), cfg, input)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if outcome == nil {
		t.Fatal("run should produce outcome")
	}
	if outcome.Content != "normal inference" {
		t.Fatalf("expected acknowledgement to flow through normal inference, got %q", outcome.Content)
	}
}
