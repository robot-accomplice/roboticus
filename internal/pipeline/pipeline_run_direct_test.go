// Code organization: test file split from pipeline_run_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/db"
	"roboticus/testutil"
)

func TestPipeline_DirectedAcknowledgementShortcut(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
	})
	cfg := PresetAPI()

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Good evening Duncan. Acknowledge this request in one sentence, then wait.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if outcome.Content != "Acknowledged; standing by." {
		t.Fatalf("outcome = %q", outcome.Content)
	}
}

func TestPipeline_UnderspecifiedCronCreateClarifiesBeforeInference(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
	})
	cfg := PresetAPI()

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "schedule a cron job that runs every 5 minutes and tell me exactly what was scheduled",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if outcome == nil {
		t.Fatal("run should produce outcome")
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "no task or command") {
		t.Fatalf("expected missing-task clarification, got %q", outcome.Content)
	}
}

func TestPipeline_FullySpecifiedCronCreateExecutesBeforeInference(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
	})
	cfg := PresetAPI()

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content:  "schedule a cron job named quiet ticker every 5 minutes with the plain task payload record tick and tell me exactly what was scheduled",
		AgentID:  "test",
		Platform: "telegram",
		ChatID:   "chat-1",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if outcome == nil {
		t.Fatal("run should produce outcome")
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	for _, want := range []string{"quiet ticker", "*/5 * * * *", "record tick"} {
		if !strings.Contains(outcome.Content, want) {
			t.Fatalf("outcome %q missing %q", outcome.Content, want)
		}
	}
	var schedule, payload, mode, channel, recipient string
	if err := store.QueryRowContext(context.Background(),
		`SELECT schedule_expr, payload_json, delivery_mode, delivery_channel, delivery_recipient
		   FROM cron_jobs WHERE name = 'quiet ticker'`).Scan(&schedule, &payload, &mode, &channel, &recipient); err != nil {
		t.Fatalf("select cron job: %v", err)
	}
	if schedule != "*/5 * * * *" || !strings.Contains(payload, "record tick") {
		t.Fatalf("stored schedule/payload = %q/%q", schedule, payload)
	}
	if mode != "push" || channel != "telegram" || recipient != "chat-1" {
		t.Fatalf("delivery = %s/%s/%s, want push/telegram/chat-1", mode, channel, recipient)
	}
	calls, err := db.NewToolsRepository(store).ListByTurn(context.Background(), outcome.TurnID)
	if err != nil {
		t.Fatalf("list tool proof: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("tool proof rows = %d, want 1", len(calls))
	}
	if calls[0].ToolName != "cron" || calls[0].Status != "success" || !strings.Contains(calls[0].Output, "record tick") {
		t.Fatalf("unexpected scheduler proof row: %#v", calls[0])
	}
}

func TestParseDirectCronAliasCreateIntent(t *testing.T) {
	sess := NewSession("sess-direct-cron-alias", "test", "Test")
	sess.AddUserMessage("For the rest of this session, 'quiet ticker' means a cron job every 5 minutes with the plain task payload record tick.")
	sess.AddAssistantMessage("Acknowledged.", nil)
	sess.AddUserMessage("Create the quiet ticker now and tell me exactly what was scheduled.")

	intent, ok := parseDirectCronAliasCreateIntent("Create the quiet ticker now and tell me exactly what was scheduled.", sess)
	if !ok {
		t.Fatal("expected explicit cron alias create intent")
	}
	if intent.Name != "quiet ticker" || intent.Schedule != "*/5 * * * *" || intent.Task != "record tick" {
		t.Fatalf("intent = %+v", intent)
	}
}

func TestPipeline_SchedulerInventoryExecutesBeforeInference(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json, delivery_mode)
		 VALUES ('cron-inventory-test', 'news_threat_monitor', 1, 'cron', '0 6 * * *', 'test', '{"task":"Review threat news"}', 'none')`); err != nil {
		t.Fatalf("insert cron job: %v", err)
	}
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
	})

	outcome, err := pipe.Run(ctx, PresetAPI(), Input{
		Content: "Please provide an inventory of the cron jobs that are or were scheduled for today",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "news_threat_monitor") || !strings.Contains(outcome.Content, "schedule=0 6 * * *") {
		t.Fatalf("unexpected inventory content: %q", outcome.Content)
	}
	calls, err := db.NewToolsRepository(store).ListByTurn(ctx, outcome.TurnID)
	if err != nil {
		t.Fatalf("list tool proof: %v", err)
	}
	if len(calls) != 1 || calls[0].ToolName != "cron" || calls[0].Status != "success" || !strings.Contains(calls[0].Output, "Cron jobs") {
		t.Fatalf("unexpected inventory proof row: %#v", calls)
	}
}

func TestParseDirectArchitectureInspectionIntentUsesPriorDocsRoot(t *testing.T) {
	sess := NewSession("sess-arch-root", "test", "Test")
	sess.SetInspectionTargetRoots([]string{"/Users/operator/code/roboticus/docs"})

	intent, ok := parseDirectArchitectureInspectionIntent("Still in the docs tree, identify architecture-related docs you see.", sess, "/Users/operator/code/roboticus")
	if !ok {
		t.Fatal("expected direct architecture docs intent")
	}
	if intent.Root != "/Users/operator/code/roboticus/docs" || !intent.DocsOnly {
		t.Fatalf("intent = %+v", intent)
	}
}

func TestPipeline_ArchitectureInspectionDirectExecutesBeforeInference(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ARCHITECTURE.md"), []byte("# Architecture"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "architecture-gap-report.md"), []byte("# Gap"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:        store,
		Executor:     exec,
		Workspace:    root,
		AllowedPaths: []string{root},
	})

	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Please review all of the subdirectories associated with the project at " + root + " and try to locate the architecture documentation. When you find it, review that documentation and compare it directly with the code.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "ARCHITECTURE.md") || !strings.Contains(outcome.Content, "internal/pipeline") {
		t.Fatalf("unexpected architecture summary: %q", outcome.Content)
	}
	calls, err := db.NewToolsRepository(store).ListByTurn(context.Background(), outcome.TurnID)
	if err != nil {
		t.Fatalf("list tool proof: %v", err)
	}
	if len(calls) != 1 || calls[0].ToolName != "glob_files" || calls[0].Status != "success" || !strings.Contains(calls[0].Output, "architecture-gap-report") {
		t.Fatalf("unexpected architecture proof row: %#v", calls)
	}
}

func TestPipeline_ArchitectureInspectionDirectFallsBackToCurrentDocsRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "architecture-rules-diagrams.md"), []byte("# Architecture"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(oldWD); err != nil {
			t.Fatalf("restore cwd: %v", err)
		}
	})
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:        store,
		Executor:     exec,
		Workspace:    root,
		AllowedPaths: []string{root},
	})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Still in the docs tree, identify architecture-related docs you see.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "architecture-rules-diagrams.md") {
		t.Fatalf("unexpected architecture docs summary: %q", outcome.Content)
	}
}
func TestPipeline_TildeDistributionDirectReportsSandboxBlocker(t *testing.T) {
	root := t.TempDir()
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:        store,
		Executor:     exec,
		Workspace:    root,
		AllowedPaths: []string{root},
	})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "give me the file distribution in the folder ~",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	lower := strings.ToLower(outcome.Content)
	for _, want := range []string{"home folder", "file distribution", "blocked by path policy"} {
		if !strings.Contains(lower, want) {
			t.Fatalf("response missing %q: %q", want, outcome.Content)
		}
	}
	calls, err := db.NewToolsRepository(store).ListByTurn(context.Background(), outcome.TurnID)
	if err != nil {
		t.Fatalf("list tool proof: %v", err)
	}
	if len(calls) != 1 || calls[0].ToolName != "list_directory" || calls[0].Status != "error" {
		t.Fatalf("unexpected distribution proof row: %#v", calls)
	}
}

func TestPipeline_FileExistenceDirectChecksNow(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "docs", "testing", "soak-suite-audit.md")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("# Audit"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{
		Store:        store,
		Executor:     exec,
		Workspace:    root,
		AllowedPaths: []string{root},
	})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Check whether " + target + " exists. Do the check now and report the observed result or a concrete blocker. Do not tell me that you will test or verify it later.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "Observed result") || !strings.Contains(outcome.Content, "exists as a file") {
		t.Fatalf("unexpected file existence response: %q", outcome.Content)
	}
	calls, err := db.NewToolsRepository(store).ListByTurn(context.Background(), outcome.TurnID)
	if err != nil {
		t.Fatalf("list tool proof: %v", err)
	}
	if len(calls) != 1 || calls[0].ToolName != "read_file" || calls[0].Status != "success" {
		t.Fatalf("unexpected file existence proof row: %#v", calls)
	}
}

func TestPipeline_MarkdownCountDirectReturnsBareNumber(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "docs")
	if err := os.MkdirAll(filepath.Join(docs, "testing"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		filepath.Join(docs, "one.md"),
		filepath.Join(docs, "testing", "two.md"),
	} {
		if err := os.WriteFile(path, []byte("# doc"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(oldWD); err != nil {
			t.Fatalf("restore cwd: %v", err)
		}
	})
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Workspace: root, AllowedPaths: []string{root}})
	first, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "For the rest of this session, 'target docs dir' means " + docs + ". When I ask for a count later, return only the number. Briefly acknowledge this setup.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("setup run: %v", err)
	}
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		SessionID: first.SessionID,
		Content:   "Count markdown files recursively in the target docs dir and return only the number.",
		AgentID:   "test",
	})
	if err != nil {
		t.Fatalf("count run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if outcome.Content != "2" {
		t.Fatalf("count output = %q, want bare number 2", outcome.Content)
	}
}

func TestPipeline_ToolActionDirectRecordsProof(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "observed.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Workspace: root, AllowedPaths: []string{root}})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "tell me about the tools you can use, pick one at random, and use it",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "list_directory") || !strings.Contains(outcome.Content, "observed.txt") {
		t.Fatalf("unexpected tool action response: %q", outcome.Content)
	}
	calls, err := db.NewToolsRepository(store).ListByTurn(context.Background(), outcome.TurnID)
	if err != nil {
		t.Fatalf("list tool proof: %v", err)
	}
	if len(calls) != 1 || calls[0].ToolName != "list_directory" || calls[0].Status != "success" {
		t.Fatalf("unexpected tool action proof row: %#v", calls)
	}
}

func TestPipeline_AllowedSubdirectoryReadDirectListsChildFiles(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "docs", "testing")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"abc-contract-soak.md", "soak-test-design.md"} {
		if err := os.WriteFile(filepath.Join(child, name), []byte("# doc"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Workspace: root, AllowedPaths: []string{root}})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Now inspect the explicit child path " + child + " under that same docs tree and report two filenames you actually observed there. Do not ask me to change configuration or allowed paths.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	if !strings.Contains(outcome.Content, "abc-contract-soak.md") || !strings.Contains(outcome.Content, "soak-test-design.md") {
		t.Fatalf("unexpected child listing response: %q", outcome.Content)
	}
}

func TestPipeline_DownloadsFolderDirectReportsSandboxBlocker(t *testing.T) {
	root := t.TempDir()
	store := testutil.TempStore(t)
	exec := &failIfCalledExecutor{}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Workspace: root, AllowedPaths: []string{root}})
	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Now look in my Downloads folder",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("executor calls = %d, want 0", exec.calls)
	}
	lower := strings.ToLower(outcome.Content)
	for _, want := range []string{"downloads", "folder scan", "blocked by path policy"} {
		if !strings.Contains(lower, want) {
			t.Fatalf("response missing %q: %q", want, outcome.Content)
		}
	}
}
func deniedArtifactRootForTest(allowedRoot string) string {
	volume := filepath.VolumeName(allowedRoot)
	if volume != "" {
		return filepath.Join(volume+string(filepath.Separator), "roboticus-soak-denied-vault")
	}
	return filepath.Join(filepath.Dir(allowedRoot), "roboticus-soak-denied-vault")
}
