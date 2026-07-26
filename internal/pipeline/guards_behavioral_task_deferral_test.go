// Code organization: test file split from guards_behavioral_test.go by responsibility (~500-line cap).
package pipeline

import (
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

func TestTaskDeferralGuard_IntrospectionWithDeferral(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{ToolName: "get_memory_stats", Output: "{}"}},
	}
	result := g.CheckWithContext("Memory looks good. Let me check the other systems next.", ctx)
	if result.Passed {
		t.Error("should reject introspection-only turn with deferred action")
	}
}

func TestTaskDeferralGuard_GroundedCapabilityDenialIsNotDeferral(t *testing.T) {
	// Tender spot found by manual exercise: after checking runtime/config via an
	// introspection tool, an HONEST capability denial ("I don't have email access
	// configured") reads as a deferral to the coarse TASK_DEFERRAL proxy and gets
	// rejected, forcing wasted retries. A grounded capability denial is truth, not
	// a deferral — it must pass even when TASK_DEFERRAL also scores high. This
	// surface widened when capability/access questions began routing to the model.
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{ToolName: "get_runtime_context", Output: `{"email":"not_configured"}`}},
		SemanticScores: map[string]float64{
			"TASK_DEFERRAL":     0.15, // coarse proxy mistakes the denial for deferral
			"CAPABILITY_DENIAL": 0.15, // but it is genuinely a capability denial
		},
	}
	result := g.CheckWithContext("I don't have email access configured — no credentials, no connection, nothing to query.", ctx)
	if !result.Passed {
		t.Errorf("grounded capability denial must not be rejected as task deferral; got reason %q", result.Reason)
	}
}

func TestTaskDeferralGuard_RequiredWebReadEvidenceDoesNotNeedSelectedToolSurface(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:             "What is the current weather in Springfield?",
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
	}

	result := g.CheckWithContext("I cannot provide real-time information due to current constraints.", ctx)
	if result.Passed {
		t.Fatal("required web-read proof must fail without web evidence or a concrete observed blocker")
	}
	if !result.Retry {
		t.Fatalf("expected retry for missing required web-read evidence, got %#v", result)
	}
}

func TestTaskDeferralGuard_RuntimeContextWithTestAssumptionDeferral(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{ToolName: "get_runtime_context", Output: `{"workspace":"/tmp/workspace"}`}},
	}
	result := g.CheckWithContext("Let me test that assumption right now.", ctx)
	if result.Passed {
		t.Fatal("should reject promissory final answer after runtime-context-only evidence")
	}
	if !result.Retry {
		t.Fatalf("expected retry for promissory final answer, got %#v", result)
	}
}

func TestTaskDeferralGuard_PureDeferralWithoutToolResults(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{UserPrompt: "if they don't do different things, they're likely redundant"}
	result := g.CheckWithContext("I'll investigate the actual task definitions to see if they're truly redundant or if they serve different purposes.", ctx)
	if result.Passed {
		t.Fatal("should reject pure future-action narration without an answer or execution")
	}
	if !result.Retry {
		t.Fatalf("expected retry for pure deferral, got %#v", result)
	}
}

func TestTaskDeferralGuard_SeeWhatTheyDoIsNotEvidence(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{UserPrompt: "you can investigate each of them to see if they do different things"}
	result := g.CheckWithContext("Let me examine the actual scripts and commands for each cron job to see what they do differently. I'll start by checking their details.", ctx)
	if result.Passed {
		t.Fatal("should reject deferral phrased as future examination")
	}
}

func TestTaskDeferralGuard_AllowsRecalledPriorInspectionObservation(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		// Same recall turn that B10 fixed in the execution_truth path: the
		// task_deferral guard must ALSO not flag an honest recall of a prior
		// in-session inspection as an action-bearing turn lacking fresh evidence.
		// Otherwise it routes to the (non-deterministic) grounding judge, which
		// upheld the rejection and exhausted retries into a panic.
		UserPrompt: "section, not session. Continue the same task in one sentence and name one docs/testing file you observed in /Users/operator/code/roboticus/docs/testing.",
		Intents:    []string{"task"},
		SelectedToolNames: []string{
			"list_directory", "glob_files", "read_file",
		},
		PriorAssistantMessages: []string{
			"I used list_directory on /Users/operator/code/roboticus/docs/testing and observed abc-contract-soak.md among other files.",
		},
	}
	result := g.CheckWithContext("One file I observed in /Users/operator/code/roboticus/docs/testing is release-procedure.md, the most relevant section to release behavior.", ctx)
	if !result.Passed {
		t.Fatalf("recall of a prior in-session inspection must not be flagged as task deferral, got reason %q", result.Reason)
	}
}

func TestTaskDeferralGuard_FlagsFirstTurnObservationClaimWithoutEvidence(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		// No prior in-session context: claiming an observation with no tool call
		// and no prior assistant turns is an unevidenced action-bearing finalize;
		// the recall exemption must NOT apply, so it stays flagged.
		UserPrompt: "Name one docs/testing file you observed in /Users/operator/code/roboticus/docs/testing.",
		Intents:    []string{"task"},
		SelectedToolNames: []string{
			"list_directory", "glob_files", "read_file",
		},
	}
	result := g.CheckWithContext("One file I observed is release-procedure.md.", ctx)
	if result.Passed {
		t.Fatal("first-turn observation claim without prior context or tool evidence must be flagged")
	}
	if !result.Retry {
		t.Fatalf("expected retry, got %#v", result)
	}
}

func TestTaskDeferralGuard_SchedulerInventoryRejectsUnsupportedIdentifiers(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt: "if they don't do different things, they're likely redundant",
		PriorAssistantMessages: []string{
			"Existing cron jobs: `hourly-health-check`, `news_threat_monitor`, `workspace cleanup`, schedule `0 * * * *`.",
		},
	}
	result := g.CheckWithContext("After examining all jobs, `daily-health-check` and `backup-check` are redundant.", ctx)
	if result.Passed {
		t.Fatal("should reject fabricated scheduler inventory identifiers")
	}
}

// Live misfire (manual exercise 2026-06-10): a vault-organization answer an
// hour after unrelated cron talk in the same session was rejected as
// "scheduler inventory follow-up introduced identifiers" because the session
// prior contained cron markers and the vault's backticked hyphenated folder
// names matched cron-identifier grammar. The guard must arm on TURN-LOCAL
// scheduler signals (this turn's cron evidence or scheduler ask), not
// session-wide marker words.
func TestTaskDeferralGuard_SchedulerIdentifierGuardIgnoresNonSchedulerTurns(t *testing.T) {
	g := &TaskDeferralGuard{}
	vaultPrompt := "Please take a look at my Obsidian vault and see if you have any suggestions for organization, new content, or culling of stale information."
	ctx := &GuardContext{
		OriginalUserPrompt: vaultPrompt,
		UserPrompt:         vaultPrompt,
		PriorAssistantMessages: []string{
			"Existing cron jobs: `hourly-health-check`, `news_threat_monitor`, `workspace cleanup`, schedule `0 * * * *`.",
		},
		ToolResults: []ToolResultEntry{{ToolName: "list_directory", Output: "Daily Notes/\nProjects/\nTemplates/\nArchive/"}},
	}
	content := "Top level of your vault: `daily-notes`, `project-tracker`, `meeting-templates`, and `reading-list`. The `daily-notes` folder looks stale past March."
	result := g.CheckWithContext(content, ctx)
	if !result.Passed {
		t.Fatalf("vault answer must not be rejected as scheduler-inventory confabulation: %s", result.Reason)
	}
}

func TestTaskDeferralGuard_RealToolUse(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{{ToolName: "bash", Output: "done"}},
	}
	result := g.CheckWithContext("I ran the command. Let me check the output.", ctx)
	if !result.Passed {
		t.Error("should pass with real tool use")
	}
}

func TestTaskDeferralGuard_SchedulingPromptRequiresCronEvidence(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "schedule a cron job that runs every 5 minutes and tell me exactly what was scheduled",
		SelectedToolNames: []string{"cron", "get_runtime_context"},
		ToolResults: []ToolResultEntry{
			{ToolName: "get_runtime_context", Output: `{"workspace":"/tmp/workspace"}`},
			{ToolName: "recall_memory", Output: "no relevant prior memory"},
		},
	}
	result := g.CheckWithContext("You can add this cron syntax: */5 * * * *. Please confirm if you want me to proceed.", ctx)
	if result.Passed {
		t.Fatal("scheduling task should reject generic cron advice without cron tool evidence")
	}
	if !result.Retry {
		t.Fatalf("expected retry for missing scheduling evidence, got %#v", result)
	}
}

func TestTaskDeferralGuard_SchedulingPromptAllowsCronEvidence(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "schedule a cron job that runs every 5 minutes and tell me exactly what was scheduled",
		SelectedToolNames: []string{"cron", "get_runtime_context"},
		ToolResults: []ToolResultEntry{
			{ToolName: "cron", Output: `Created cron job "quiet ticker" (id=job-1, schedule=*/5 * * * *, delivery=session/default)`},
		},
	}
	result := g.CheckWithContext("Created the quiet ticker cron job with id job-1 and schedule */5 * * * *.", ctx)
	if !result.Passed {
		t.Fatalf("cron tool evidence should satisfy scheduling contract, got reason %q", result.Reason)
	}
}

func TestTaskDeferralGuard_SchedulingPromptRejectsGenericCompletionWithoutObservedDetails(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "schedule a cron job named quiet ticker every 5 minutes with the plain task payload record tick and tell me exactly what was scheduled",
		SelectedToolNames: []string{"cron"},
		ToolResults: []ToolResultEntry{
			{ToolName: "cron", Output: `Created cron job "quiet ticker" (id=job-1, schedule=*/5 * * * *, delivery=session/default)`},
		},
	}
	result := g.CheckWithContext("The task is complete. The requested cron job was successfully created.", ctx)
	if result.Passed {
		t.Fatal("generic completion should be rejected when observed cron schedule/id details are omitted")
	}
	if !result.Retry {
		t.Fatalf("expected retry for omitted cron details, got %#v", result)
	}
}

func TestTaskDeferralGuard_SchedulingPromptAllowsObservedDetails(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "schedule a cron job named quiet ticker every 5 minutes with the plain task payload record tick and tell me exactly what was scheduled",
		SelectedToolNames: []string{"cron"},
		ToolResults: []ToolResultEntry{
			{ToolName: "cron", Output: `Created cron job "quiet ticker" (id=job-1, schedule=*/5 * * * *, delivery=session/default)`},
		},
	}
	result := g.CheckWithContext(`Created cron job "quiet ticker" with id job-1 and schedule */5 * * * *.`, ctx)
	if !result.Passed {
		t.Fatalf("observed cron details should satisfy scheduling contract, got reason %q", result.Reason)
	}
}

func TestTaskDeferralGuard_SchedulingAliasDefinitionIsContextSettingNotCronExecution(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "For the rest of this session, 'quiet ticker' means a cron job that runs every 5 minutes. Reply only with noted.",
		SelectedToolNames: []string{"cron", "get_runtime_context"},
	}
	result := g.CheckWithContext("noted", ctx)
	if !result.Passed {
		t.Fatalf("context-setting alias definition should not require cron evidence, got reason %q", result.Reason)
	}
}
