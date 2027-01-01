// Code organization: test file split from turn_policy_test.go by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"roboticus/internal/core"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/perception"
	"roboticus/internal/pipeline/tasksynth"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/session"
)

func TestDeriveTurnEnvelopePolicy_DatasetContinuationKeepsWebReadSurface(t *testing.T) {
	sess := session.New("s1", "default", "Duncan")
	sess.AddUserMessage("Perhaps you can help me plan for my trip by giving me a breakdown of weather and political conditions at either end of my journey and telling me how they might impact my flights and packing.")
	sess.AddAssistantMessage("Mind filling in the blanks?\n\n1. Departure city\n2. Exact travel date", nil)
	sess.AddUserMessage("I live in Geneva, Switzerland and will likely depart on Thursday or Friday of this week")
	sess.AddAssistantMessage("Got it — Geneva to Dubai, departing Thursday May 28 or Friday May 29.\n\nI can look up flights, weather, visa requirements, or anything else you need for the trip. Want me to start with flight options on those two days?", nil)
	expanded, correction := ContextualizeShortFollowup(sess, "give me the whole dataset")
	if correction {
		t.Fatal("dataset continuation should not be classified as correction")
	}

	synthesis := tasksynth.SynthesizeTaskState(expanded, 5, []string{"web search current weather flight status travel"})
	policyContent := EffectiveTurnPolicyContent(expanded, sess)
	got := turnpolicy.DeriveTurnEnvelopePolicyClassified(policyContent, synthesis, perception.BuildPerceptionClassified(policyContent, synthesis, liveWebLeaningTurn), 5, liveWebLeaningTurn, core.TurnEnvelopesConfig{})

	if got.ToolProfile != turnpolicy.ToolProfileFocusedWebRead {
		t.Fatalf("ToolProfile = %q, want %q", got.ToolProfile, turnpolicy.ToolProfileFocusedWebRead)
	}
	if got.LightweightToolSurface {
		t.Fatal("dataset continuation with live travel data must not suppress web-read tools")
	}
}

func TestEffectiveTurnPolicyContent_DatasetContinuationInheritsPriorLiveInfo(t *testing.T) {
	sess := session.New("s1", "default", "Duncan")
	prior := "Perhaps you can help me plan for my trip by giving me a breakdown of weather and political conditions at either end of my journey and telling me how they might impact my flights and packing."
	sess.AddUserMessage(prior)
	sess.AddAssistantMessage("I need your destination before I can pull the live data.", nil)
	sess.AddUserMessage("I live in Geneva, Switzerland and will likely depart on Thursday or Friday of this week.")
	sess.AddAssistantMessage("I still need the destination before I can look up current weather, travel advisories, and flight impact.", nil)

	got := resolvedPolicyContent(sess, "Give me the whole dataset, including sources.", prior)

	if !strings.Contains(got, priorLiveInfoPolicyNote) {
		t.Fatalf("policy content did not mark inherited live-info context: %q", got)
	}
	if !strings.Contains(got, "weather and political conditions") || !strings.Contains(got, "impact my flights") {
		t.Fatalf("policy content did not preserve prior live-info task: %q", got)
	}
	synthesis := tasksynth.SynthesizeTaskState(got, 5, []string{"web search current weather flight status travel"})
	policy := turnpolicy.DeriveTurnEnvelopePolicyClassified(got, synthesis, perception.BuildPerceptionClassified(got, synthesis, liveWebLeaningTurn), 5, liveWebLeaningTurn, core.TurnEnvelopesConfig{})
	if policy.ToolProfile != turnpolicy.ToolProfileFocusedWebRead {
		t.Fatalf("ToolProfile = %q, want %q", policy.ToolProfile, turnpolicy.ToolProfileFocusedWebRead)
	}
}

func TestApplyToolPolicy_FocusedWebReadExcludesRuntimeContext(t *testing.T) {
	sess := session.New("sess-web-focused", "agent-1", "Test")
	pruner := &countingPolicyPruner{
		pinned: []string{"browser_snapshot", "browser_navigate"},
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "search_memories"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "browser_snapshot"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "browser_navigate"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 4, EmbeddingStatus: "ok"}, nil
		},
	}

	stats, err := applyToolPolicy(context.Background(), turnpolicy.TurnEnvelopePolicy{
		Weight:         turnpolicy.TurnWeightStandard,
		ToolProfile:    turnpolicy.ToolProfileFocusedWebRead,
		AllowRetrieval: false,
		MaxTools:       6,
	}, sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := toolDefNamesForPolicy(sess.SelectedToolDefs())
	if containsString(got, "get_runtime_context") {
		t.Fatalf("selected tools = %v, want runtime self-inspection excluded", got)
	}
	if containsString(got, "search_memories") {
		t.Fatalf("selected tools = %v, want memory retrieval excluded", got)
	}
	if !containsString(got, "browser_snapshot") || !containsString(got, "browser_navigate") {
		t.Fatalf("selected tools = %v, want browser tools preserved", got)
	}
	if stats.CandidatesSelected != 2 {
		t.Fatalf("selected count = %d, want 2", stats.CandidatesSelected)
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyFocusedSchedulingPinsSchedulingTools(t *testing.T) {
	sess := session.New("sess-schedule", "agent-1", "Test")
	pruner := &countingPolicyPruner{}
	prunerResult := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_memories"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "cron"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	}
	pruner.fn = func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
		return prunerResult, agenttools.ToolSearchStats{
			CandidatesSelected: len(prunerResult),
			EmbeddingStatus:    "ok",
		}, nil
	}

	stats, err := applyToolPolicy(context.Background(), turnpolicy.TurnEnvelopePolicy{
		Weight:              turnpolicy.TurnWeightStandard,
		MaxTools:            4,
		ToolProfile:         turnpolicy.ToolProfileFocusedScheduling,
		AllowRetryExpansion: true,
	}, sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := sess.SelectedToolDefs()
	if len(got) != 2 {
		t.Fatalf("selected tools = %d, want 2", len(got))
	}
	if got[0].Function.Name != "cron" || got[1].Function.Name != "get_runtime_context" {
		t.Fatalf("unexpected focused scheduling tool order: %+v", got)
	}
	if stats.CandidatesSelected != 2 {
		t.Fatalf("candidates selected = %d, want 2", stats.CandidatesSelected)
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyFocusedInspectionPinsFilesystemTools(t *testing.T) {
	sess := session.New("sess-inspect", "agent-1", "Test")
	pruner := &countingPolicyPruner{}
	prunerResult := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_memories"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "glob_files"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	}
	pruner.fn = func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
		return prunerResult, agenttools.ToolSearchStats{
			CandidatesSelected: len(prunerResult),
			EmbeddingStatus:    "ok",
		}, nil
	}

	stats, err := applyToolPolicy(context.Background(), turnpolicy.TurnEnvelopePolicy{
		Weight:              turnpolicy.TurnWeightStandard,
		MaxTools:            4,
		ToolProfile:         turnpolicy.ToolProfileFocusedInspection,
		AllowRetryExpansion: true,
	}, sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := sess.SelectedToolDefs()
	if len(got) != 4 {
		t.Fatalf("selected tools = %d, want 4", len(got))
	}
	if got[0].Function.Name != "glob_files" {
		t.Fatalf("first tool = %q, want glob_files", got[0].Function.Name)
	}
	if got[1].Function.Name != "list_directory" {
		t.Fatalf("second tool = %q, want list_directory", got[1].Function.Name)
	}
	if got[2].Function.Name != "read_file" {
		t.Fatalf("third tool = %q, want read_file", got[2].Function.Name)
	}
	if got[3].Function.Name != "get_runtime_context" {
		t.Fatalf("fourth tool = %q, want get_runtime_context", got[3].Function.Name)
	}
	if stats.CandidatesSelected != 4 {
		t.Fatalf("selected count = %d, want 4", stats.CandidatesSelected)
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyFocusedAnalysisAuthoringPinsInspectionAndWriteTools(t *testing.T) {
	sess := session.New("sess-report", "agent-1", "Test")
	pruner := &countingPolicyPruner{}
	prunerResult := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_memories"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "inventory_projects"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_files"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "glob_files"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "compose-subagent"}},
	}
	pruner.fn = func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
		return prunerResult, agenttools.ToolSearchStats{
			CandidatesSelected: len(prunerResult),
			EmbeddingStatus:    "ok",
		}, nil
	}

	stats, err := applyToolPolicy(context.Background(), turnpolicy.TurnEnvelopePolicy{
		Weight:              turnpolicy.TurnWeightStandard,
		MaxTools:            8,
		ToolProfile:         turnpolicy.ToolProfileFocusedAnalysisAuthoring,
		AllowRetryExpansion: true,
	}, sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := sess.SelectedToolDefs()
	if len(got) != 8 {
		t.Fatalf("selected tools = %d, want 8", len(got))
	}
	wantOrder := []string{"inventory_projects", "list_directory", "bash", "search_files", "glob_files", "read_file", "write_file", "get_runtime_context"}
	for i, want := range wantOrder {
		if got[i].Function.Name != want {
			t.Fatalf("tool[%d] = %q, want %q", i, got[i].Function.Name, want)
		}
	}
	if stats.CandidatesSelected != 8 {
		t.Fatalf("selected count = %d, want 8", stats.CandidatesSelected)
	}
}

type countingPolicyPruner struct {
	calls   int
	fn      func(context.Context, *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error)
	pinned  []string
	pinFunc func(*session.Session) []string
}

func (p *countingPolicyPruner) PruneTools(ctx context.Context, sess *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
	if p.fn != nil {
		return p.fn(ctx, sess)
	}
	p.calls++
	return []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "web_search"}}}, agenttools.ToolSearchStats{
		CandidatesSelected: 1,
		EmbeddingStatus:    "ok",
	}, nil
}

func (p *countingPolicyPruner) AlwaysIncluded(sess *session.Session) []string {
	if p.pinFunc != nil {
		return p.pinFunc(sess)
	}
	return p.pinned
}

func toolDefNamesForPolicy(defs []llm.ToolDef) []string {
	out := make([]string, 0, len(defs))
	for _, def := range defs {
		out = append(out, def.Function.Name)
	}
	return out
}

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

// TestApplyToolPolicy_PinSurvivesProfileAdmitList verifies the v1.0.8
// admission contract: when a tool name is operator-pinned via the
// pruner's AlwaysIncluder surface, the policy stage MUST NOT drop it
// even if the per-profile OperationClass admit list would normally
// reject it. Authority-mutating tools remain the one explicit
// exception (covered by AuthorityMutationOverridesPin below).
func TestApplyToolPolicy_PinSurvivesProfileAdmitList(t *testing.T) {
	sess := session.New("sess-pin-admit", "agent-1", "Test")
	pruner := &countingPolicyPruner{
		pinned: []string{"orchestrate-subagents"},
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "orchestrate-subagents"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 2, EmbeddingStatus: "ok"}, nil
		},
	}
	_, err := applyToolPolicy(context.Background(), turnpolicy.TurnEnvelopePolicy{
		Weight:      turnpolicy.TurnWeightStandard,
		MaxTools:    4,
		ToolProfile: turnpolicy.ToolProfileFocusedInspection,
	}, sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := sess.SelectedToolDefs()
	names := make(map[string]bool, len(got))
	for _, d := range got {
		names[d.Function.Name] = true
	}
	if !names["orchestrate-subagents"] {
		t.Fatalf("pinned tool dropped by FocusedInspection admit list; got %v", got)
	}
}

// TestApplyToolPolicy_PinSurvivesMaxToolsTruncation verifies that pin
// names returned by the pruner are not silently dropped when the
// post-filter tool count exceeds MaxTools. The pinned name must reach
// the loop's selected surface even if MaxTools requires displacing an
// unpinned candidate.
func TestApplyToolPolicy_PinSurvivesMaxToolsTruncation(t *testing.T) {
	sess := session.New("sess-pin-trunc", "agent-1", "Test")
	pruner := &countingPolicyPruner{
		pinned: []string{"obsidian_write"},
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "search_files"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "glob_files"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "obsidian_write"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 6, EmbeddingStatus: "ok"}, nil
		},
	}
	_, err := applyToolPolicy(context.Background(), turnpolicy.TurnEnvelopePolicy{
		Weight:               turnpolicy.TurnWeightStandard,
		MaxTools:             3,
		RequireArtifactWrite: true,
		ToolProfile:          turnpolicy.ToolProfileFocusedAuthoring,
	}, sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := sess.SelectedToolDefs()
	if len(got) > 3+1 { // allow at most one slot widening to honor the pin
		t.Fatalf("MaxTools truncation produced %d tools, want at most 4", len(got))
	}
	found := false
	for _, d := range got {
		if d.Function.Name == "obsidian_write" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("pin obsidian_write dropped during MaxTools truncation; got %v", got)
	}
}

// TestApplyToolPolicy_AuthorityMutationOverridesPin verifies that
// pinning is NOT a backdoor around authority-layer confinement. On an
// artifact-write turn, a pinned name that mutates the authority layer
// must still be removed. The tool declares the operation class; the
// turn policy grants no exception.
func TestApplyToolPolicy_AuthorityMutationOverridesPin(t *testing.T) {
	sess := session.New("sess-auth-override", "agent-1", "Test")
	pruner := &countingPolicyPruner{
		pinned: []string{"ingest_policy"},
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "ingest_policy"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "obsidian_write"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 2, EmbeddingStatus: "ok"}, nil
		},
	}
	_, err := applyToolPolicy(context.Background(), turnpolicy.TurnEnvelopePolicy{
		Weight:               turnpolicy.TurnWeightStandard,
		MaxTools:             4,
		RequireArtifactWrite: true,
		ToolProfile:          turnpolicy.ToolProfileFocusedAuthoring,
	}, sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	for _, d := range sess.SelectedToolDefs() {
		if d.Function.Name == "ingest_policy" {
			t.Fatalf("pinned authority-mutating tool ingest_policy should be removed on an artifact-write turn")
		}
	}
}

func TestApplyToolPolicy_RetrievalExclusionOverridesMemoryPin(t *testing.T) {
	sess := session.New("sess-memory-pin-override", "agent-1", "Test")
	pruner := &countingPolicyPruner{
		pinned: []string{"recall_memory"},
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "cron"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 3, EmbeddingStatus: "ok"}, nil
		},
	}
	_, err := applyToolPolicy(context.Background(), turnpolicy.TurnEnvelopePolicy{
		Weight:         turnpolicy.TurnWeightStandard,
		MaxTools:       4,
		ToolProfile:    turnpolicy.ToolProfileFocusedScheduling,
		AllowRetrieval: false,
	}, sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := toolDefNamesForPolicy(sess.SelectedToolDefs())
	if containsString(got, "recall_memory") {
		t.Fatalf("memory pins should not override focused scheduling retrieval exclusion; got %v", got)
	}
	if !containsString(got, "cron") {
		t.Fatalf("focused scheduling surface should keep cron; got %v", got)
	}
}
