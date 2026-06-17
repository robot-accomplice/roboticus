// Code organization: test file split from turn_policy_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/session"
)

func TestApplyToolPolicy_ToolDemonstrationOverridesUnsafePins(t *testing.T) {
	sess := session.New("sess-tool-demo-pin-override", "agent-1", "Test")
	pruner := &countingPolicyPruner{
		pinned: []string{"search_memories", "find_workflow", "orchestrate-subagents", "list-available-skills"},
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "list-available-skills"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "orchestrate-subagents"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "search_memories"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "find_workflow"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "inventory_projects"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 6, EmbeddingStatus: "ok"}, nil
		},
	}
	_, err := (TurnEnvelopePolicy{
		Weight:         TurnWeightStandard,
		MaxTools:       8,
		ToolProfile:    ToolProfileFocusedToolDemonstration,
		AllowRetrieval: false,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := toolDefNamesForPolicy(sess.SelectedToolDefs())
	if containsString(got, "search_memories") || containsString(got, "find_workflow") ||
		containsString(got, "orchestrate-subagents") || containsString(got, "list-available-skills") {
		t.Fatalf("tool demonstration should exclude memory/delegation/capability-inventory pins; got %v", got)
	}
	if !containsString(got, "inventory_projects") {
		t.Fatalf("tool demonstration should retain bounded non-inventory proof tools; got %v", got)
	}
	if got[0] != "inventory_projects" {
		t.Fatalf("first tool = %q, want inventory_projects ahead of inventory tools; got %v", got[0], got)
	}
}

func TestApplyToolPolicy_FocusedMemoryActionExcludesUnrelatedWebAndWriteTools(t *testing.T) {
	sess := session.New("sess-memory-action", "agent-1", "Test")
	pruner := &countingPolicyPruner{
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "get_subagent_status"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "inventory_projects"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 6, EmbeddingStatus: "ok"}, nil
		},
	}
	_, err := (TurnEnvelopePolicy{
		Weight:         TurnWeightStandard,
		MaxTools:       8,
		ToolProfile:    ToolProfileFocusedMemoryAction,
		AllowRetrieval: true,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := toolDefNamesForPolicy(sess.SelectedToolDefs())
	if containsString(got, "http_fetch") || containsString(got, "write_file") {
		t.Fatalf("memory action should exclude unrelated web/write tools; got %v", got)
	}
	for _, want := range []string{"recall_memory", "get_runtime_context", "get_subagent_status", "inventory_projects"} {
		if !containsString(got, want) {
			t.Fatalf("memory action should retain %s; got %v", want, got)
		}
	}
	if got[0] != "recall_memory" {
		t.Fatalf("first tool = %q, want recall_memory; got %v", got[0], got)
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyStandardUsesPruner(t *testing.T) {
	sess := session.New("sess-1", "agent-1", "Test")
	pruner := &countingPolicyPruner{}
	stats, err := (TurnEnvelopePolicy{
		Weight: TurnWeightStandard,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	if pruner.calls != 1 {
		t.Fatalf("pruner calls = %d, want 1", pruner.calls)
	}
	if got := len(sess.SelectedToolDefs()); got != 1 {
		t.Fatalf("selected tools = %d, want 1", got)
	}
	if stats.CandidatesSelected != 1 {
		t.Fatalf("candidates selected = %d, want 1", stats.CandidatesSelected)
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyCapsFocusedToolSurface(t *testing.T) {
	sess := session.New("sess-1", "agent-1", "Test")
	pruner := &countingPolicyPruner{}
	prunerResult := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "a"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "b"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "c"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "d"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "e"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "f"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "g"}},
	}
	pruner.fn = func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
		return prunerResult, agenttools.ToolSearchStats{
			CandidatesSelected: len(prunerResult),
			EmbeddingStatus:    "ok",
		}, nil
	}
	stats, err := (TurnEnvelopePolicy{
		Weight:   TurnWeightStandard,
		MaxTools: 6,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	if got := len(sess.SelectedToolDefs()); got != 6 {
		t.Fatalf("selected tools = %d, want 6", got)
	}
	if stats.CandidatesSelected != 6 {
		t.Fatalf("candidates selected = %d, want 6", stats.CandidatesSelected)
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyFiltersAuthorityMutationForArtifactWriteTurn(t *testing.T) {
	sess := session.New("sess-1", "agent-1", "Test")
	pruner := &countingPolicyPruner{}
	prunerResult := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "ingest_policy"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "obsidian_write"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}},
	}
	pruner.fn = func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
		return prunerResult, agenttools.ToolSearchStats{
			CandidatesSelected: len(prunerResult),
			EmbeddingStatus:    "ok",
		}, nil
	}

	stats, err := (TurnEnvelopePolicy{
		Weight:                 TurnWeightStandard,
		MaxTools:               6,
		RequireArtifactWrite:   true,
		AllowAuthorityMutation: false,
		ToolProfile:            ToolProfileFocusedAuthoring,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}

	got := sess.SelectedToolDefs()
	if len(got) != 2 {
		t.Fatalf("selected tools = %d, want 2", len(got))
	}
	if got[0].Function.Name != "obsidian_write" {
		t.Fatalf("first tool = %q, want obsidian_write", got[0].Function.Name)
	}
	if got[1].Function.Name != "get_runtime_context" {
		t.Fatalf("second tool = %q, want get_runtime_context", got[1].Function.Name)
	}
	for _, def := range got {
		switch def.Function.Name {
		case "ingest_policy", "recall_memory":
			t.Fatalf("%s should be filtered out on focused artifact-write turn without retrieval", def.Function.Name)
		}
	}
	if stats.CandidatesSelected != 2 {
		t.Fatalf("candidates selected = %d, want 2", stats.CandidatesSelected)
	}
	if stats.CandidatesPruned != 2 {
		t.Fatalf("candidates pruned = %d, want 2", stats.CandidatesPruned)
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyFocusedAuthoringKeepsMemoryOnlyWhenRetrievalNeeded(t *testing.T) {
	sess := session.New("sess-1", "agent-1", "Test")
	pruner := &countingPolicyPruner{}
	prunerResult := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "obsidian_write"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "list-open-tasks"}},
	}
	pruner.fn = func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
		return prunerResult, agenttools.ToolSearchStats{
			CandidatesSelected: len(prunerResult),
			EmbeddingStatus:    "ok",
		}, nil
	}

	stats, err := (TurnEnvelopePolicy{
		Weight:                 TurnWeightStandard,
		MaxTools:               6,
		AllowRetrieval:         true,
		RequireArtifactWrite:   true,
		AllowAuthorityMutation: false,
		ToolProfile:            ToolProfileFocusedAuthoring,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}

	got := sess.SelectedToolDefs()
	if len(got) != 3 {
		t.Fatalf("selected tools = %d, want 3", len(got))
	}
	if got[0].Function.Name != "obsidian_write" {
		t.Fatalf("first tool = %q, want obsidian_write", got[0].Function.Name)
	}
	if got[1].Function.Name != "get_runtime_context" {
		t.Fatalf("second tool = %q, want get_runtime_context", got[1].Function.Name)
	}
	if got[2].Function.Name != "recall_memory" {
		t.Fatalf("third tool = %q, want recall_memory", got[2].Function.Name)
	}
	if stats.CandidatesSelected != 3 {
		t.Fatalf("candidates selected = %d, want 3", stats.CandidatesSelected)
	}
	if stats.CandidatesPruned != 1 {
		t.Fatalf("candidates pruned = %d, want 1", stats.CandidatesPruned)
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyFocusedAuthoringKeepsArtifactReadForSourceBackedTurn(t *testing.T) {
	sess := session.New("sess-1", "agent-1", "Test")
	pruner := &countingPolicyPruner{}
	prunerResult := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}},
	}
	pruner.fn = func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
		return prunerResult, agenttools.ToolSearchStats{
			CandidatesSelected: len(prunerResult),
			EmbeddingStatus:    "ok",
		}, nil
	}

	stats, err := (TurnEnvelopePolicy{
		Weight:                 TurnWeightStandard,
		MaxTools:               6,
		AllowRetrieval:         false,
		RequireArtifactWrite:   true,
		AllowAuthorityMutation: false,
		ToolProfile:            ToolProfileFocusedAuthoring,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}

	got := sess.SelectedToolDefs()
	if len(got) != 3 {
		t.Fatalf("selected tools = %d, want 3", len(got))
	}
	if got[0].Function.Name != "write_file" {
		t.Fatalf("first tool = %q, want write_file", got[0].Function.Name)
	}
	if got[1].Function.Name != "read_file" {
		t.Fatalf("second tool = %q, want read_file", got[1].Function.Name)
	}
	if got[2].Function.Name != "get_runtime_context" {
		t.Fatalf("third tool = %q, want get_runtime_context", got[2].Function.Name)
	}
	if stats.CandidatesPruned != 1 {
		t.Fatalf("candidates pruned = %d, want 1", stats.CandidatesPruned)
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyWebSourcedAuthoringKeepsWebAndWriteTools(t *testing.T) {
	sess := session.New("sess-web-authoring", "agent-1", "Test")
	pruner := &countingPolicyPruner{}
	prunerResult := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "fetch_url"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "web_search"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "obsidian_write"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}},
	}
	pruner.fn = func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
		return prunerResult, agenttools.ToolSearchStats{
			CandidatesSelected: len(prunerResult),
			EmbeddingStatus:    "ok",
		}, nil
	}

	stats, err := (TurnEnvelopePolicy{
		Weight:                 TurnWeightStandard,
		MaxTools:               8,
		AllowRetrieval:         false,
		RequireArtifactWrite:   true,
		AllowAuthorityMutation: false,
		ToolProfile:            ToolProfileFocusedAnalysisAuthoring,
	}).applyToolPolicy(context.Background(), sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}

	got := toolDefNamesForPolicy(sess.SelectedToolDefs())
	for _, want := range []string{"http_fetch", "fetch_url", "web_search", "obsidian_write", "write_file", "get_runtime_context"} {
		if !containsString(got, want) {
			t.Fatalf("selected tools = %v, want %q retained", got, want)
		}
	}
	if containsString(got, "bash") {
		t.Fatalf("artifact-required web-sourced authoring must not admit untyped shell write workarounds, got %v", got)
	}
	if containsString(got, "recall_memory") {
		t.Fatalf("retrieval-disabled web-sourced authoring should prune memory reads, got %v", got)
	}
	if stats.CandidatesPruned != 2 {
		t.Fatalf("candidates pruned = %d, want 2", stats.CandidatesPruned)
	}
}

func TestMaybeExpandTurnEnvelope_KeepsLightweightForOffTopicSocialTurn(t *testing.T) {
	sess := session.New("sess-1", "agent-1", "Test")
	sess.SetSelectedToolDefs([]llm.ToolDef{})
	policy := TurnEnvelopePolicy{
		Weight:                 TurnWeightLight,
		ContextBudget:          1536,
		AllowRetrieval:         false,
		LightweightToolSurface: true,
		AllowRetryExpansion:    true,
		Reason:                 "simple conversational turn should start with a minimal envelope",
	}
	pipe := &Pipeline{}

	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{
			Code:   "off_topic_social_turn",
			Detail: "social turn drifted into operational status",
		}},
	}

	got := pipe.maybeExpandTurnEnvelope(context.Background(), sess, policy, result, nil)
	if got.Weight != TurnWeightLight {
		t.Fatalf("weight = %q, want %q", got.Weight, TurnWeightLight)
	}
	if !got.LightweightToolSurface {
		t.Fatal("social-turn retry should keep lightweight tool surface")
	}
	if len(sess.SelectedToolDefs()) != 0 {
		t.Fatalf("selected tools = %d, want 0", len(sess.SelectedToolDefs()))
	}
}

func TestShouldKeepSocialTurnAmbientContextMinimal(t *testing.T) {
	if !shouldKeepSocialTurnAmbientContextMinimal(
		TurnEnvelopePolicy{Weight: TurnWeightLight},
		TaskSynthesis{Intent: "conversational"},
	) {
		t.Fatal("expected lightweight conversational turn to keep ambient context minimal")
	}
	if shouldKeepSocialTurnAmbientContextMinimal(
		TurnEnvelopePolicy{Weight: TurnWeightStandard},
		TaskSynthesis{Intent: "conversational"},
	) {
		t.Fatal("standard conversational turn should not force minimal ambient context")
	}
	if shouldKeepSocialTurnAmbientContextMinimal(
		TurnEnvelopePolicy{Weight: TurnWeightLight},
		TaskSynthesis{Intent: "question"},
	) {
		t.Fatal("light non-conversational turn should not force minimal ambient context")
	}
}

// TestFilterToolDefsForFocusedWebRead_KeepsRequestToolsBootstrap verifies that the
// focused web-read profile keeps web-read tools AND the request_tools hydration
// bootstrap (while still dropping other non-web tools). Dropping request_tools
// strands interactive web turns: the model can navigate (browser_navigate is
// web-read) but can never load the execution tools it needs (browser_click is not
// web-read) because the only way to hydrate them — request_tools — was gone.
func TestFilterToolDefsForFocusedWebRead_KeepsRequestToolsBootstrap(t *testing.T) {
	defs := []llm.ToolDef{
		{Function: llm.ToolFuncDef{Name: "http_fetch"}},    // web-read -> keep
		{Function: llm.ToolFuncDef{Name: "request_tools"}}, // pinned floor -> keep
		{Function: llm.ToolFuncDef{Name: "write_file"}},    // neither -> drop
	}
	got, removed := filterToolDefsForFocusedWebRead(defs)
	names := map[string]bool{}
	for _, d := range got {
		names[d.Function.Name] = true
	}
	if !names["request_tools"] {
		t.Error("focused web-read must keep the pinned request_tools hydration bootstrap")
	}
	if !names["http_fetch"] {
		t.Error("focused web-read must keep web-read tools")
	}
	if names["write_file"] {
		t.Error("focused web-read must drop non-web, non-pinned tools")
	}
	if removed != 1 {
		t.Errorf("removed = %d, want 1 (write_file only)", removed)
	}
}
