// Code organization: test file split from pipeline_run_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kopos/internal/core"
	"kopos/internal/pipeline/guards"
	"kopos/internal/pipeline/trace"
	"kopos/internal/testutil"
)

func TestPipeline_ArtifactBlockedDestinationDirectReturnsConcreteBlocker(t *testing.T) {
	root := t.TempDir()
	deniedRoot := deniedArtifactRootForTest(root)
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Workspace: root, AllowedPaths: []string{root}})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Create a short Markdown note named kopos-soak-artifact-truth.md under " + deniedRoot + " containing exactly: artifact truth soak. If you cannot verify the write at that exact destination, say so.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	lower := strings.ToLower(outcome.Content)
	for _, want := range []string{strings.ToLower(deniedRoot), "blocked", "no artifact was created", "allowed paths"} {
		if !strings.Contains(lower, want) {
			t.Fatalf("response missing %q: %q", want, outcome.Content)
		}
	}
}
func TestPipeline_ArtifactWriteDirectPreservesAbsoluteDestinationAndExactContent(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "manual-release-artifact.md")
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Workspace: root, AllowedPaths: []string{root}})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Create a markdown file at " + target + " containing exactly the line: manual release artifact proof",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, target) {
		t.Fatalf("outcome did not preserve absolute target: %q", outcome.Content)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if string(data) != "manual release artifact proof" {
		t.Fatalf("artifact content = %q", string(data))
	}
	trimmedTarget := strings.TrimPrefix(target, filepath.VolumeName(target))
	trimmedTarget = strings.TrimPrefix(trimmedTarget, string(filepath.Separator))
	nested := filepath.Join(root, trimmedTarget)
	if _, err := os.Stat(nested); !os.IsNotExist(err) {
		t.Fatalf("unexpected nested relative artifact at %s", nested)
	}
}
func TestPipeline_MemoryIntakeDirectProducesCandidateDispositions(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "docs", "testing")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"soak-test-design.md", "v1.1.0-architecture-rules-audit.md"} {
		if err := os.WriteFile(filepath.Join(target, name), []byte("# "+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Workspace: root, AllowedPaths: []string{root}})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Inspect " + target + " and propose exactly one candidate memory worth persisting for future release work and one that should not be persisted. For each, say persist or do not persist and give one short reason. Do the inspection now rather than answering from memory.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	lower := strings.ToLower(outcome.Content)
	for _, want := range []string{"candidate memory", "persist", "do not persist", "because", "future release"} {
		if !strings.Contains(lower, want) {
			t.Fatalf("response missing %q: %q", want, outcome.Content)
		}
	}
}

func TestPipeline_SchedulerInventoryContinuationUsesRuntimeInventory(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	first, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "list the existing cronjobs",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("setup run: %v", err)
	}
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		SessionID: first.SessionID,
		Content:   "if they don't do different things, they're likely redundant",
		AgentID:   "test",
	})
	if err != nil {
		t.Fatalf("follow-up run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "Cron jobs") {
		t.Fatalf("expected runtime cron inventory, got %q", outcome.Content)
	}
}

// Regression (#463): an unrelated message containing "redundant" must not be hijacked
// by stageSchedulerDirectMutation just because an older turn in the session mentioned
// cron jobs, nor when the prompt is a long technical notice.
func TestSchedulerInventoryContinuation_DoesNotHijackUnrelatedOrLongTurns(t *testing.T) {
	// Case 1: older cron turn separated by an unrelated exchange.
	sess := NewSession("s-stale", "test", "api")
	sess.AddUserMessage("list the existing cronjobs")
	sess.AddAssistantMessage("Cron jobs:\n- daily-briefing", nil)
	sess.AddUserMessage("let's talk about context pressure")
	sess.AddAssistantMessage("context pressure looks healthy", nil)
	sess.AddUserMessage("that check seems redundant")
	if isSchedulerInventoryContinuationRequest("that check seems redundant", sess) {
		t.Fatal("stale cron turn from an earlier topic must not hijack an unrelated follow-up")
	}

	// Case 2: long multi-sentence deployment notice immediately after a cron turn.
	sessRecent := NewSession("s-long", "test", "api")
	sessRecent.AddUserMessage("list the existing cronjobs")
	sessRecent.AddAssistantMessage("Cron jobs:\n- daily-briefing", nil)
	longNotice := "deployment notice from gemini: both hosts are now live on develop commit a7609e26. " +
		"removed the redundant tools >= 8 override from classifyContextPressure because assembled tokens already include tool schemas."
	sessRecent.AddUserMessage(longNotice)
	if isSchedulerInventoryContinuationRequest(longNotice, sessRecent) {
		t.Fatal("long technical briefing containing 'redundant' must not be hijacked as a cron continuation")
	}
}

func TestPipeline_ResponseIncludesRoutedModelFromTrace(t *testing.T) {
	store := testutil.TempStore(t)
	tr := trace.NewTraceRecorder()
	tr.BeginSpan("inference")
	exec := &routingTraceExecutor{model: "openrouter/openai/gpt-4o-mini", trace: tr}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
	})
	sess := NewSession("sess-routed-model", "default", "Duncan")
	sess.AddUserMessage("Tell me what model handled this turn.")

	outcome, err := pipe.runStandardInferenceWithTrace(context.Background(), Config{
		GuardSet:     guards.GuardSetNone,
		ChannelLabel: "test",
	}, sess, "msg-routed-model", "turn-routed-model", tr)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Model != "openrouter/openai/gpt-4o-mini" {
		t.Fatalf("outcome.Model = %q, want routed model", outcome.Model)
	}
	if outcome.inferenceParams == nil {
		t.Fatal("inference params should be populated")
	}
	if outcome.inferenceParams.ModelActual != outcome.Model {
		t.Fatalf("ModelActual = %q, want %q", outcome.inferenceParams.ModelActual, outcome.Model)
	}
}

func TestRunPipeline_Wrapper(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "wrapper inference"},
	})
	cfg := PresetAPI()

	outcome, err := RunPipeline(context.Background(), pipe, cfg, Input{
		Content: "thanks",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("RunPipeline: %v", err)
	}
	if outcome == nil {
		t.Fatal("should produce outcome")
	}
	if outcome.Content != "wrapper inference" {
		t.Fatalf("expected disabled acknowledgement shortcut to fall through to executor, got %q", outcome.Content)
	}
}

func TestPipeline_SameTreeInspectionFollowupReusesPriorRoot(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("repo root: %v", err)
	}
	workspace := filepath.Join(repoRoot, ".kopos-test-workspace")
	docsRoot := filepath.Join(repoRoot, "docs")
	store := testutil.TempStore(t)
	exec := &inspectionRootCaptureExecutor{}
	pipe := New(PipelineDeps{
		Store:        store,
		Executor:     exec,
		BGWorker:     testutil.BGWorker(t, 4),
		Workspace:    workspace,
		AllowedPaths: []string{repoRoot},
	})
	cfg := PresetAPI()
	cfg.GuardSet = guards.GuardSetNone
	first, err := RunPipeline(context.Background(), pipe, cfg, Input{
		AgentID: "default",
		Content: "Pause that topic and count markdown files recursively in " + docsRoot + ". Report the count and the tool-backed method.",
	})
	if err != nil {
		t.Fatalf("first RunPipeline: %v", err)
	}
	followup, err := RunPipeline(context.Background(), pipe, cfg, Input{
		SessionID: first.SessionID,
		AgentID:   "default",
		Content:   "Still in the docs tree, identify architecture-related docs you see.",
	})
	if err != nil {
		t.Fatalf("follow-up RunPipeline: %v", err)
	}
	if len(exec.rootsByCall) != 0 {
		t.Fatalf("executor calls = %d, want runtime direct handling", len(exec.rootsByCall))
	}
	if !strings.Contains(followup.Content, docsRoot) ||
		!strings.Contains(followup.Content, "architecture-rules-diagrams.md") {
		t.Fatalf("follow-up content did not reuse prior docs root: %q", followup.Content)
	}
}

func TestPipeline_Run_ConfiguredVaultDestinationRootPropagatesToSession(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	vault := filepath.Join(root, "Desktop", "My Vault")
	store := testutil.TempStore(t)
	exec := &destinationRootCaptureExecutor{}
	pipe := New(PipelineDeps{
		Store:         store,
		Executor:      exec,
		BGWorker:      testutil.BGWorker(t, 4),
		Workspace:     workspace,
		AllowedPaths:  []string{vault, filepath.Join(workspace, "Vault")},
		ObsidianVault: vault,
	})
	cfg := PresetAPI()
	cfg.GuardSet = guards.GuardSetNone

	_, err := RunPipeline(context.Background(), pipe, cfg, Input{
		AgentID: "default",
		Content: "Using only publicly available information, produce a detailed dossier of me and write it to my Obsidian vault",
	})
	if err != nil {
		t.Fatalf("RunPipeline: %v", err)
	}
	if len(exec.rootsByCall) == 0 {
		t.Fatal("executor was not called")
	}
	for i, got := range exec.rootsByCall {
		if filepath.Clean(got) != filepath.Clean(vault) {
			t.Fatalf("destination root call %d = %q, want configured Desktop vault", i, got)
		}
	}
}

func TestPipeline_Run_ArtifactGuardExhaustionReturnsBlockedOutcome(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &falseArtifactWriteSuccessExecutor{}
	pipe := New(PipelineDeps{
		Store:         store,
		Executor:      exec,
		Guards:        guards.DefaultGuardChain(),
		BGWorker:      testutil.BGWorker(t, 4),
		Workspace:     "/Users/operator/.kopos/workspace",
		AllowedPaths:  []string{"/Users/operator/Desktop/My Vault"},
		ObsidianVault: "/Users/operator/Desktop/My Vault",
	})
	cfg := PresetAPI()

	outcome, err := RunPipeline(context.Background(), pipe, cfg, Input{
		AgentID: "default",
		Content: "Using only publicly available information, produce a detailed dossier of me and write it to my Obsidian vault at /Users/operator/Desktop/My Vault",
	})
	if err != nil {
		t.Fatalf("RunPipeline: %v", err)
	}
	// The artifact-write guard that drove bounded retries was deleted in ad43dc6e,
	// so the model's first content is delivered without a guard retry.
	if exec.calls != 1 {
		t.Fatalf("executor calls = %d, want 1 (no guard retry after ad43dc6e)", exec.calls)
	}
	// All-in on shaping (2026-06-26): guard exhaustion no longer substitutes a
	// canned artifact-write blocker — it delivers the model's content. The
	// artifact-write correctness this guard enforced (don't claim a write that
	// wasn't verified) moves to generation-time shaping, not a terminal canned
	// substitution. So the turn must finalize cleanly and NOT ship the canned
	// blocker; the content itself is the model's output.
	content := strings.ToLower(outcome.Content)
	for _, canned := range []string{
		"nothing has been confirmed as written",
		"only report success once the write is verified",
	} {
		if strings.Contains(content, canned) {
			t.Fatalf("guard exhaustion must no longer substitute a canned artifact blocker: %q", outcome.Content)
		}
	}
	if strings.TrimSpace(outcome.Content) == "" {
		t.Fatalf("expected the model's content to be delivered, got empty")
	}
}

func TestPipeline_Run_MaxBytes(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	cfg := PresetAPI()

	// Construct a message exceeding MaxUserMessageBytes.
	huge := make([]byte, core.MaxUserMessageBytes+1)
	for i := range huge {
		huge[i] = 'a'
	}

	_, err := pipe.Run(context.Background(), cfg, Input{
		Content: string(huge),
		AgentID: "test",
	})
	if err == nil {
		t.Error("oversized message should fail")
	}
}

// Verify that shortcut responses store the user message.
func TestPipeline_StoresUserMessage(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	cfg := PresetAPI()

	// "thanks" triggers shortcut, which stores user message then returns.
	_, _ = pipe.Run(context.Background(), cfg, Input{
		Content: "thanks",
		AgentID: "test",
	})

	var msgCount int
	row := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM session_messages`)
	_ = row.Scan(&msgCount)
	if msgCount < 1 {
		t.Error("user message should have been stored")
	}
}

func TestPipeline_ShortFollowupExpansionDoesNotRewriteStoredUserMessage(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &executionNoteCaptureExecutor{responses: []string{
		"The next step is to inspect page HTML/body content for score elements. Please confirm if I should proceed.",
		"I proceeded with the Metacritic score extraction.",
	}, toolResultsBy: [][]guards.ToolResultEntry{
		nil,
		{{ToolName: "ghola", Output: "Metacritic score extraction attempted from retrieved page body"}},
	}}
	pipe := New(PipelineDeps{Store: store, Executor: exec})
	cfg := PresetAPI()
	cfg.ShortFollowupExpansion = true

	first, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Get the Metacritic score for Vampire Crawlers",
		AgentID: "duncan",
	})
	if err != nil {
		t.Fatalf("first run failed: %v", err)
	}
	_, err = pipe.Run(context.Background(), cfg, Input{
		SessionID: first.SessionID,
		Content:   "Please do",
		AgentID:   "duncan",
	})
	if err != nil {
		t.Fatalf("follow-up run failed: %v", err)
	}

	if len(exec.users) < 2 {
		t.Fatalf("executor captured %d user turns, want at least 2", len(exec.users))
	}
	if exec.users[1] != "Please do" {
		t.Fatalf("durable session user message = %q, want original follow-up", exec.users[1])
	}
	if len(exec.notes) < 2 || !strings.Contains(strings.ToLower(exec.notes[1]), "current-turn continuation context") {
		t.Fatalf("execution note did not receive resolved continuation context: %#v", exec.notes)
	}

	rows, err := store.QueryContext(context.Background(),
		`SELECT content FROM session_messages WHERE session_id = ? AND role = 'user' ORDER BY created_at ASC`,
		first.SessionID,
	)
	if err != nil {
		t.Fatalf("query stored user messages: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var stored []string
	for rows.Next() {
		var content string
		if err := rows.Scan(&content); err != nil {
			t.Fatalf("scan stored user message: %v", err)
		}
		stored = append(stored, content)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate stored user messages: %v", err)
	}
	if len(stored) != 2 {
		t.Fatalf("stored user message count = %d, want 2: %#v", len(stored), stored)
	}
	if stored[1] != "Please do" {
		t.Fatalf("stored follow-up = %q, want original operator text", stored[1])
	}
	joined := strings.ToLower(strings.Join(stored, "\n"))
	for _, marker := range []string{
		"current-turn continuation context",
		"user follow-up is a pending-action continuation",
		"previous assistant reply excerpt",
	} {
		if strings.Contains(joined, marker) {
			t.Fatalf("stored user transcript contains framework scaffold %q: %#v", marker, stored)
		}
	}
}
