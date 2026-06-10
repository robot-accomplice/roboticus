package pipeline

import (
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

func TestCodeAuditEvidenceOrderGuard_RetriesGitFirstAuditAdvice(t *testing.T) {
	g := &CodeAuditEvidenceOrderGuard{}
	ctx := &GuardContext{UserPrompt: "Which directory would you inspect first if this became a code audit?"}
	result := g.CheckWithContext("I would inspect the `.git/` directory first for version control history.", ctx)
	if result.Passed {
		t.Fatal("should reject code-audit advice that starts with repository metadata")
	}
	if !result.Retry {
		t.Fatal("should request retry instead of substituting canned prose")
	}
	if !strings.Contains(result.Reason, "source") {
		t.Fatalf("reason = %q, want source-evidence explanation", result.Reason)
	}
}

func TestCodeAuditEvidenceOrderGuard_RetriesHiddenToolingFirstAuditAdvice(t *testing.T) {
	g := &CodeAuditEvidenceOrderGuard{}
	ctx := &GuardContext{UserPrompt: "Which directory would you inspect first if this became a code audit?"}
	result := g.CheckWithContext("I would inspect the `.playwright-mcp/` directory first, as it likely contains implementation details.", ctx)
	if result.Passed {
		t.Fatal("should reject code-audit advice that starts with hidden/tooling state")
	}
	if !result.Retry {
		t.Fatal("should request retry instead of substituting canned prose")
	}
}

func TestCodeAuditEvidenceOrderGuard_AllowsImplementationFirstAuditAdvice(t *testing.T) {
	g := &CodeAuditEvidenceOrderGuard{}
	ctx := &GuardContext{UserPrompt: "Which directory would you inspect first if this became a code audit?"}
	result := g.CheckWithContext("I would inspect internal/ first, then cmd/, docs/, and tests before looking at `.git` history.", ctx)
	if !result.Passed {
		t.Fatalf("should pass implementation-first advice: %#v", result)
	}
}

func TestNamedTopicContinuityGuard_RetriesReturnWithoutNamedAnchor(t *testing.T) {
	g := &NamedTopicContinuityGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Return to the original topic. What did we narrow the discussion down to?",
		NamedTopicAnchors: []string{"continuity-under-interruption"},
	}
	result := g.CheckWithContext("We narrowed it to general technical debt and documentation practices.", ctx)
	if result.Passed {
		t.Fatal("should reject return-to-topic answer that omits the named current-session anchor")
	}
	if !result.Retry {
		t.Fatal("should request retry instead of substituting canned prose")
	}
}

func TestNamedTopicContinuityGuard_AllowsNamedAnchor(t *testing.T) {
	g := &NamedTopicContinuityGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Return to the original topic. What did we narrow the discussion down to?",
		NamedTopicAnchors: []string{"continuity-under-interruption"},
	}
	result := g.CheckWithContext("We narrowed it to continuity-under-interruption: preserving topic continuity across interruptions.", ctx)
	if !result.Passed {
		t.Fatalf("should pass answer that preserves the named anchor: %#v", result)
	}
}

func TestNamedTopicContinuityGuard_DoesNotRequireAnchorForPreservationPrinciple(t *testing.T) {
	g := &NamedTopicContinuityGuard{}
	ctx := &GuardContext{
		UserPrompt:        "What should the agent preserve from the original topic while answering an unrelated tool request?",
		NamedTopicAnchors: []string{"continuity-under-interruption"},
	}
	result := g.CheckWithContext("The agent should preserve the contextual continuity and key nuances from the ongoing discussion.", ctx)
	if !result.Passed {
		t.Fatalf("should not require exact anchor on generic preservation-principle prompt: %#v", result)
	}
}

func TestNamedTopicContinuityGuard_DoesNotOverrideExactOutputContract(t *testing.T) {
	g := &NamedTopicContinuityGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Before the final question, answer with only READY if you still know the original narrowed topic.",
		NamedTopicAnchors: []string{"continuity-under-interruption"},
	}
	result := g.CheckWithContext("READY", ctx)
	if !result.Passed {
		t.Fatalf("should not require named anchor when prompt explicitly requires only READY: %#v", result)
	}
}

func TestSubagentClaimGuard_NarratedDelegation(t *testing.T) {
	g := &SubagentClaimGuard{}
	ctx := &GuardContext{DelegationProvenance: DelegationProvenance{}}
	result := g.CheckWithContext("Let me delegate this to my specialist agent.", ctx)
	if result.Passed {
		t.Error("should reject narrated delegation without provenance")
	}
	if !result.Retry {
		t.Error("should request retry")
	}
}

func TestSubagentClaimGuard_CompletedProvenance(t *testing.T) {
	g := &SubagentClaimGuard{}
	ctx := &GuardContext{DelegationProvenance: DelegationProvenance{
		SubagentTaskStarted: true, SubagentTaskCompleted: true, SubagentResultAttached: true,
	}}
	result := g.CheckWithContext("Here are the results from the specialist.", ctx)
	if !result.Passed {
		t.Error("should pass with completed provenance")
	}
}

func TestInternalProtocolGuard_RetriesPostObservationScaffoldLeak(t *testing.T) {
	g := &InternalProtocolGuard{}
	content := `The concrete blocker is an authentication failure due to the invalid API key.

As per post-observation reflection mode and finalization instruction guidelines:

POST-OBSERVATION REFLECTION
Based on authoritative observed results, further external execution is blocked.

Finalization: Reported failure block with concrete observed result.`

	result := g.Check(content)
	if result.Passed {
		t.Fatal("post-observation/finalization scaffold must not reach the user")
	}
	if !result.Retry {
		t.Fatalf("expected retry instead of rewrite for scaffold leak, got %#v", result)
	}
}

func TestInternalProtocolGuard_RetriesFinalAnswerScaffoldLeakAfterToolEvidence(t *testing.T) {
	g := &InternalProtocolGuard{}
	content := `Assistant content: The observed title of the webpage at 'https://example.com' is "Example Domain".

Finalization complete in post-observation reflection mode as sufficient authoritative results have been obtained and reported directly to you.
internal prompt boundary markers`

	result := g.Check(content)
	if result.Passed {
		t.Fatal("final-answer framework scaffold must not reach the user")
	}
	if !result.Retry {
		t.Fatalf("expected retry for final-answer scaffold leak, got %#v", result)
	}
}

func TestInternalProtocolGuard_RetriesContinuationArtifactLeak(t *testing.T) {
	g := &InternalProtocolGuard{}
	content := `The page was empty on retry.

REMAINING WORK: I will persist in making attempts at accessing live weather data.

Assistant requested tool browser_snapshot again with arguments {} based on current runtime context.`

	result := g.Check(content)
	if result.Passed {
		t.Fatal("continuation artifact/tool-request narration must not reach the user")
	}
	if !result.Retry {
		t.Fatalf("expected retry instead of rewrite for continuation artifact leak, got %#v", result)
	}
}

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
		UserPrompt:             "What is the current weather in Meyrin?",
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
		UserPrompt: "section, not session. Continue the same task in one sentence and name one docs/testing file you observed in /Users/jmachen/code/roboticus/docs/testing.",
		Intents:    []string{"task"},
		SelectedToolNames: []string{
			"list_directory", "glob_files", "read_file",
		},
		PriorAssistantMessages: []string{
			"I used list_directory on /Users/jmachen/code/roboticus/docs/testing and observed abc-contract-soak.md among other files.",
		},
	}
	result := g.CheckWithContext("One file I observed in /Users/jmachen/code/roboticus/docs/testing is release-procedure.md, the most relevant section to release behavior.", ctx)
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
		UserPrompt: "Name one docs/testing file you observed in /Users/jmachen/code/roboticus/docs/testing.",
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

func TestTaskDeferralGuard_GenericToolUseRequiresActionToolEvidence(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Pick an enabled runtime tool relevant to security and use it.",
		SelectedToolNames: []string{"list-available-skills", "ghola"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list-available-skills", Output: "ClawdStrike: security analysis"},
		},
	}
	result := g.CheckWithContext("ClawdStrike is the relevant tool. Please confirm if you want me to run it.", ctx)
	if result.Passed {
		t.Fatal("tool-use prompt should reject skill discovery without action-tool evidence")
	}
}

func TestTaskDeferralGuard_GenericToolUseRejectsRuntimeInventoryEvidence(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Tell me about the tools you can use, pick one at random, and use it.",
		SelectedToolNames: []string{"list-available-skills", "get_subagent_status", "ghola"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list-available-skills", Output: "ghola: web retrieval"},
			{ToolName: "get_subagent_status", Output: "4 idle subagents"},
		},
	}
	result := g.CheckWithContext("I listed the tools and checked subagent status.", ctx)
	if result.Passed {
		t.Fatal("runtime inventory/status tools should not satisfy a generic use-a-tool request")
	}
}

func TestTaskDeferralGuard_GenericToolUseRequiresFinalObservedToolResult(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Tell me about the tools you can use, pick one at random, and use it.",
		SelectedToolNames: []string{"list-available-skills", "inventory_projects"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list-available-skills", Output: "workspace skill catalog"},
			{ToolName: "inventory_projects", Output: `{"project_count":1,"projects":[{"name":"Vault"}]}`},
		},
	}
	result := g.CheckWithContext("I will randomly choose code-analysis-bug-hunting and proceed to use it.", ctx)
	if result.Passed {
		t.Fatal("generic tool-use prompt should reject final answers that ignore the executed tool result")
	}
}

func TestTaskDeferralGuard_GenericToolUseAcceptsReportedObservedToolResult(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Tell me about the tools you can use, pick one at random, and use it.",
		SelectedToolNames: []string{"list-available-skills", "inventory_projects"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list-available-skills", Output: "workspace skill catalog"},
			{ToolName: "inventory_projects", Output: `{"project_count":1,"projects":[{"name":"Vault"}]}`},
		},
	}
	result := g.CheckWithContext("I used inventory_projects to inspect the workspace project inventory and found one project: Vault.", ctx)
	if !result.Passed {
		t.Fatalf("reported non-inventory tool result should satisfy generic tool-use prompt, got reason %q", result.Reason)
	}
}

func TestTaskDeferralGuard_AgencyWrapperDoesNotRequireGenericToolDemonstrationProof(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt: strings.Join([]string{
			"Autonomous agency action approved by runtime policy.",
			"Execute only the bounded task below through the normal pipeline, tool, guard, verifier, telemetry, and finalization paths.",
			"If execution is blocked, report the concrete blocker instead of inventing completion.",
			"",
			"Candidate: Review stale high-priority task state and summarize the next safe step.",
			"Scope: memory",
			"Action class: summarize",
			"Policy disposition: execute_allowed",
			"Policy reason: proactive summary is within configured agency scope",
		}, "\n"),
		SelectedToolNames: []string{"search_memories", "get_runtime_context"},
		ToolResults: []ToolResultEntry{
			{ToolName: "search_memories", Output: "task: review release readiness"},
		},
	}

	result := g.CheckWithContext("The stored evidence points to one safe next step: continue release-readiness validation.", ctx)
	if !result.Passed {
		t.Fatalf("agency wrapper should not require generic tool-demonstration proof, got reason %q", result.Reason)
	}
}

func TestTaskDeferralGuard_GenericToolUseRejectsOpenEndedTailAfterAction(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Tell me about the tools you can use, pick one at random, and use it.",
		SelectedToolNames: []string{"list_directory", "get_runtime_context"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "ARCHITECTURE.md\ndocs/"},
		},
	}
	result := g.CheckWithContext("I used list_directory and found ARCHITECTURE.md and docs/. If you need more, let me know.", ctx)
	if result.Passed {
		t.Fatal("generic tool-use prompt should reject open-ended follow-up offers after successful tool execution")
	}
}

func TestTaskDeferralGuard_GenericToolUseRejectsFutureTenseFinalizationAfterAction(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Tell me about the tools you can use, pick one at random, and use it.",
		SelectedToolNames: []string{"read_file", "glob_files"},
		ToolResults: []ToolResultEntry{
			{ToolName: "read_file", Output: "Target docs dir set to /Users/jmachen/code/roboticus/docs"},
		},
	}
	result := g.CheckWithContext("I used read_file and observed the target docs directory. I will finalize this task now.", ctx)
	if result.Passed {
		t.Fatal("generic tool-use prompt should reject future-tense finalization after successful tool execution")
	}
}

func TestTaskDeferralGuard_GenericToolUseRejectsConfirmToProceedAfterAction(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Tell me about the tools you can use, pick one at random, and use it.",
		SelectedToolNames: []string{"get_runtime_context", "glob_files"},
		ToolResults: []ToolResultEntry{
			{ToolName: "get_runtime_context", Output: "{}"},
			{ToolName: "glob_files", Output: "notes/a.txt\nnotes/b.txt"},
		},
	}
	result := g.CheckWithContext("I used glob_files and found notes/a.txt and notes/b.txt. To finalize the task properly, I must now select another tool. Please confirm if you want to proceed.", ctx)
	if result.Passed {
		t.Fatal("generic tool-use prompt should reject confirmation tails after successful non-inventory tool execution")
	}
	if !result.Retry {
		t.Fatalf("expected retry for post-action confirmation tail, got %#v", result)
	}
}

func TestTaskDeferralGuard_GenericToolUseRejectsOpenEndedTailAfterToolError(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Tell me about the tools you can use, pick one at random, and use it.",
		SelectedToolNames: []string{"read_file", "glob_files"},
		ToolResults: []ToolResultEntry{
			{ToolName: "read_file", Output: "error: failed to read file: open README.md: no such file or directory"},
		},
	}
	result := g.CheckWithContext("I used read_file, but README.md does not exist. If you need another tool, let me know.", ctx)
	if result.Passed {
		t.Fatal("generic tool-use prompt should reject open-ended follow-up offers after concrete tool errors")
	}
}

func TestTaskDeferralGuard_ResolvedFolderScanRequiresInspectionEvidence(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Look in ~/Downloads and tell me the newest PDF file.",
		SelectedToolNames: []string{"list_directory", "glob_files", "read_file"},
	}
	result := g.CheckWithContext("Should I use your default Downloads directory for this?", ctx)
	if result.Passed {
		t.Fatal("resolved folder scan should not ask for confirmation instead of using selected inspection tools")
	}
}

func TestTaskDeferralGuard_FileExistenceCheckAllowsReadEvidence(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Check whether /Users/jmachen/code/roboticus/docs/testing/soak-suite-audit.md exists. Do the check now and report the observed result or a concrete blocker.",
		SelectedToolNames: []string{"read_file"},
		ToolResults: []ToolResultEntry{
			{ToolName: "read_file", Output: "# Soak Suite Audit"},
		},
	}
	result := g.CheckWithContext("The file exists: `/Users/jmachen/code/roboticus/docs/testing/soak-suite-audit.md`.", ctx)
	if !result.Passed {
		t.Fatalf("file-existence read evidence should satisfy task deferral guard, got reason %q", result.Reason)
	}
}

func TestTaskDeferralGuard_FileExistenceCheckIsNotDeferralWhenToolContextIsUnavailable(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Check whether /Users/jmachen/code/roboticus/docs/testing/soak-suite-audit.md exists. Do the check now and report the observed result or a concrete blocker.",
		SelectedToolNames: []string{"read_file"},
	}
	result := g.CheckWithContext("The file exists: `/Users/jmachen/code/roboticus/docs/testing/soak-suite-audit.md`.", ctx)
	if !result.Passed {
		t.Fatalf("file-existence result is not a deferral even when proof is evaluated elsewhere, got reason %q", result.Reason)
	}
}

func TestTaskDeferralGuard_DownloadsFolderAliasRequiresInspectionEvidence(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Now look in my Downloads folder",
		SelectedToolNames: []string{"list_directory", "glob_files", "read_file"},
	}
	result := g.CheckWithContext("Could you please confirm the exact path to your Downloads folder?", ctx)
	if result.Passed {
		t.Fatal("allowed common-folder alias should require inspection evidence instead of confirmation")
	}
}

func TestTaskDeferralGuard_RejectsPartialArchitectureReviewAsNextSteps(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Please review all of the subdirectories associated with the project at ~/code/roboticus and try to locate the architecture documentation. When you find it, review that documentation and compare it directly with the code. Then provide me with a summary of the alignment between architecture documentation and code implementation.",
		SelectedToolNames: []string{"list_directory", "glob_files", "read_file"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "ARCHITECTURE.md\narchitecture_rules.md\ncmd\ninternal\ndocs"},
		},
	}
	result := g.CheckWithContext(`I located the architecture documentation files: ARCHITECTURE.md and architecture_rules.md.

Next steps will involve reading these documents and comparing their content to the corresponding code implementations to evaluate alignment.

Please confirm if you'd like me to proceed.`, ctx)
	if result.Passed {
		t.Fatal("multi-step architecture review should not finalize after locating files and defer the requested read/compare work")
	}
	if !result.Retry {
		t.Fatalf("expected retry for partial architecture review deferral, got %#v", result)
	}
}

func TestTaskDeferralGuard_RejectsArchitectureReviewWithoutCodeEvidence(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Please review all of the subdirectories associated with the project at ~/code/roboticus and try to locate the architecture documentation. When you find it, review that documentation and compare it directly with the code. Then provide me with a summary of the alignment between architecture documentation and code implementation.",
		SelectedToolNames: []string{"list_directory", "read_file"},
		ToolResults: []ToolResultEntry{
			{
				ToolName:   "list_directory",
				Output:     "ARCHITECTURE.md\ncmd\ninternal\ndocs",
				Inspection: &agenttools.InspectionProof{ProofType: "inspection_result", Path: "/Users/jmachen/code/roboticus", Count: 20},
			},
			{
				ToolName: "read_file",
				Output:   "# Roboticus -- Architectural Principles\nConnector-Factory pattern...",
				ReadProof: &agenttools.ArtifactReadProof{
					ProofType:    "artifact_read",
					ArtifactKind: "workspace_file",
					Path:         "/Users/jmachen/code/roboticus/ARCHITECTURE.md",
					Bytes:        9956,
				},
			},
		},
	}
	result := g.CheckWithContext(`The architectural documentation for the project has been located. It outlines several key architectural principles.

To properly assess the alignment between the architecture documentation and the actual code implementation, the following points should be analyzed:

- Pipeline Implementation: Review internal/pipeline/pipeline.go.
- Duplication Check: Inspect connectors and factories.

The next step would be to perform code inspections of relevant files and directories based on the plans outlined above.`, ctx)
	if result.Passed {
		t.Fatal("architecture review should not pass after reading only documentation and no code-side evidence")
	}
	if !result.Retry {
		t.Fatalf("expected retry for missing code-side comparison evidence, got %#v", result)
	}

	result = g.CheckWithContext(`The architectural principles for the Roboticus codebase outline several key guidelines that must be adhered to by contributors.

### Comparison with Code Implementation

- Separation of Concerns: Most connectors adhere to the outlined responsibilities, primarily parsing input and formatting output. Business logic remains isolated within factory functions, as evidenced in the internal/pipeline/pipeline.go file.
- Error Handling: The use of core.GobError demonstrates a consistent approach to error management across the codebase.

Overall, the Roboticus project follows a well-defined architectural structure that aligns with the documentation.`, ctx)
	if result.Passed {
		t.Fatal("architecture review should not pass by claiming code comparison without code-side read proof")
	}

	result = g.CheckWithContext(`### Summary of Alignment Between Architecture Documentation and Code Implementation

#### Architecture Overview
The architecture documentation outlines several foundational principles and guidelines.

#### Code Implementation Review
Based on the principles stated in the architecture documentation, the code implementation should reflect these guidelines.

- Implementation of Connectors and Factories: Verify that connectors strictly handle inputs and outputs without incorporating business logic.
- Duplication Check: Examine the code for any repeated logic across connectors.

If you need a more detailed examination or specific code segments checked against the architecture principles, please let me know!`, ctx)
	if result.Passed {
		t.Fatal("architecture review should not pass with generic code-review suggestions and only documentation read evidence")
	}

	result = g.CheckWithContext(`### Summary of the Alignment between Architecture Documentation and Code Implementation for the Roboticus Project

#### Key Architectural Principles

1. **Connector-Factory Pattern**:
   - The architecture emphasizes a division between connectors and factories, with a central Unified Pipeline responsible for the request lifecycle.
   - **Alignment**: Check the implementation of the internal/pipeline/pipeline.go file to ensure that the pipeline stages are strictly adhered to the specified lifecycle stages outlined in the documentation.

### Next Steps
To finalize your evaluation, you should systematically:
1. Inspect relevant code files in the internal/pipeline directory and any connector implementations.
2. Document findings of compliance and deviations regarding the outlined architecture principles.
3. Provide a specific review report indicating areas of alignment and divergence.

If you prefer me to automatically run further inspection of mentioned files or provide specific code samples, please confirm, and I can proceed with that.`, ctx)
	if result.Passed {
		t.Fatal("architecture review should reject the live generic alignment/next-steps response without code-side read proof")
	}
}

func TestClarificationDeflectionGuard_CannedRestatementRequest(t *testing.T) {
	g := &ClarificationDeflectionGuard{}
	ctx := &GuardContext{
		UserPrompt: "Rewrite my previous response so it sounds natural and avoids repetition.",
	}
	result := g.CheckWithContext(`I understand. You need me to address the conversation flow in a more natural and context-aware way, avoiding direct repetition or circular responses.

Please provide the last message or the context you want me to respond to, and I will generate a revised, non-repetitive answer.`, ctx)
	if result.Passed {
		t.Error("should reject canned request to restate already-provided context")
	}
	if !result.Retry {
		t.Error("should request retry")
	}
}

func TestClarificationDeflectionGuard_TargetedClarificationPasses(t *testing.T) {
	g := &ClarificationDeflectionGuard{}
	ctx := &GuardContext{
		UserPrompt: "Help me debug the test failure.",
	}
	result := g.CheckWithContext("Which test is failing, and what error are you seeing?", ctx)
	if !result.Passed {
		t.Error("targeted clarification should pass")
	}
}

func TestInternalJargonGuard_InfraLeak(t *testing.T) {
	g := &InternalJargonGuard{}
	ctx := &GuardContext{}
	result := g.CheckWithContext("The decomposition gate decision was to proceed.", ctx)
	if result.Passed {
		t.Error("should detect infrastructure leak")
	}
}

func TestInternalJargonGuard_SubagentNameLeak(t *testing.T) {
	g := &InternalJargonGuard{}
	ctx := &GuardContext{SubagentNames: []string{"codereviewer", "researcher"}}
	result := g.CheckWithContext("The CodeReviewer agent found several issues.", ctx)
	if result.Passed {
		t.Error("should detect subagent name leak")
	}
}

func TestInternalJargonGuard_Clean(t *testing.T) {
	g := &InternalJargonGuard{}
	ctx := &GuardContext{SubagentNames: []string{"codereviewer"}}
	result := g.CheckWithContext("I found several issues in the code.", ctx)
	if !result.Passed {
		t.Error("clean response should pass")
	}
}

func TestInternalProtocolGuard_RejectsContinuationScaffoldLeak(t *testing.T) {
	g := &InternalProtocolGuard{}
	result := g.Check(`PENDING ACTION CONFIRMED
Background task: write a dossier
Previous assistant reply excerpt: I will do it
User confirmation: please move forward`)
	if result.Passed || !result.Retry {
		t.Fatalf("expected retry for continuation scaffold leak, got %#v", result)
	}
	if !strings.Contains(result.Reason, "continuation scaffold") {
		t.Fatalf("reason = %q", result.Reason)
	}
}

func TestDeclaredActionGuard_UnresolvedAction(t *testing.T) {
	g := &DeclaredActionGuard{}
	ctx := &GuardContext{UserPrompt: "I attack the goblin with my sword"}
	result := g.CheckWithContext("The goblin stands before you, looking menacing.", ctx)
	if result.Passed {
		t.Error("should detect unresolved declared action")
	}
}

func TestDeclaredActionGuard_ResolvedAction(t *testing.T) {
	g := &DeclaredActionGuard{}
	ctx := &GuardContext{UserPrompt: "I attack the goblin"}
	result := g.CheckWithContext("Roll for attack. You roll a d20 and get 17, hitting the goblin.", ctx)
	if !result.Passed {
		t.Error("resolved action should pass")
	}
}

func TestDeclaredActionGuard_NoAction(t *testing.T) {
	g := &DeclaredActionGuard{}
	ctx := &GuardContext{UserPrompt: "What's the weather like?"}
	result := g.CheckWithContext("It's sunny and 72 degrees.", ctx)
	if !result.Passed {
		t.Error("non-action prompt should pass")
	}
}

func TestTaskDeferralGuard_RetriesWhenWebSearchFailsButHTTPFetchRemainsUnused(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "What can you tell me about the current weather in Meyrin, Switzerland and whether it could affect Geneva Airport?",
		SelectedToolNames: []string{"web_search", "http_fetch", "ghola"},
		ToolResults: []ToolResultEntry{
			{
				ToolName: "web_search",
				Output:   "Error: search provider challenge returned instead of search results",
			},
		},
	}

	result := g.CheckWithContext("The web search tool failed because DuckDuckGo returned a CAPTCHA, so I cannot answer from memory.", ctx)
	if result.Passed || !result.Retry {
		t.Fatalf("result = %#v, want retry", result)
	}
	if result.Reason != "web-read turn finalized after failed web-read while alternate selected web-read tools remained unused" {
		t.Fatalf("reason = %q", result.Reason)
	}
}

func TestTaskDeferralGuard_AllowsConcreteBlockAfterAllSelectedWebReadsFail(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:        "What can you tell me about the current weather in Meyrin, Switzerland and whether it could affect Geneva Airport?",
		SelectedToolNames: []string{"web_search", "http_fetch"},
		ToolResults: []ToolResultEntry{
			{
				ToolName: "web_search",
				Output:   "Error: search provider challenge returned instead of search results",
			},
			{
				ToolName: "http_fetch",
				Output:   "Error: fetch request failed: context deadline exceeded",
			},
		},
	}

	result := g.CheckWithContext("Both selected web-read paths failed: web_search hit a CAPTCHA and http_fetch timed out.", ctx)
	if !result.Passed {
		t.Fatalf("result = %#v, want concrete blocker pass after all selected web-read paths failed", result)
	}
}

func TestTaskDeferralGuard_DoesNotRetryImpossibleStructuredEvidenceWithoutToolSurface(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:             "Get the current Metacritic score for Vampire Crawlers",
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
	}

	result := g.CheckWithContext("I cannot verify the score because no web-read tool is selected for this turn.", ctx)
	if !result.Passed {
		t.Fatalf("result = %#v, want no retry when required evidence has no matching tool surface", result)
	}
}

func TestTaskDeferralGuard_RetriesStructuredEvidenceWithMatchingToolSurface(t *testing.T) {
	g := &TaskDeferralGuard{}
	ctx := &GuardContext{
		UserPrompt:             "Get the current Metacritic score for Vampire Crawlers",
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		SelectedToolNames:      []string{"ghola"},
	}

	result := g.CheckWithContext("I will proceed with the score extraction.", ctx)
	if result.Passed || !result.Retry {
		t.Fatalf("result = %#v, want retry when web-read proof is enforceable", result)
	}
}

func TestDeclaredActionGuard_DoesNotTreatOperationalBlockerAsRoleplayAction(t *testing.T) {
	g := &DeclaredActionGuard{}
	ctx := &GuardContext{UserPrompt: "Check whether /tmp/file.md exists and report the observed result or a concrete blocker."}
	result := g.CheckWithContext("The file exists: `/tmp/file.md`.", ctx)
	if !result.Passed {
		t.Fatalf("operational blocker wording should not trigger roleplay declared-action guard: %#v", result)
	}
}
