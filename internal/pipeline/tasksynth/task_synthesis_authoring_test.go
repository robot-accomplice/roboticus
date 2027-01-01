// Code organization: test file split from task_synthesis_test.go by responsibility (~500-line cap).
package tasksynth

import (
	"testing"

	"roboticus/internal/pipeline/classify"
)

func TestSynthesizeTaskState_InspectionBackedReportAuthoringIsTaskNotCreative(t *testing.T) {
	prompt := "Generate a report on all development projects in my code directory, include project path, project name, project language(s), first edit date, last edit date, and whether the project is out of date with the remote origin repo, then write the report as a new document to my Obsidian vault on my Desktop."
	cl := classify.TurnClassification{
		Classified:          true,
		ArtifactWriteMargin: classify.TurnArtifactWriteThreshold + 0.01,
		InspectionMargin:    classify.TurnInspectionThreshold + 0.01,
	}
	result := SynthesizeTaskStateClassified(prompt, 1, nil, cl)

	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("inspection-backed report authoring should not widen into retrieval by default")
	}
}

func TestSynthesizeTaskState_SourceBackedCodeTaskUsesNeutralRetrieval(t *testing.T) {
	prompt := "Refactor the configuration parser to support hot-reload with validation, rollback on failure, and emit structured change events."
	result := SynthesizeTaskStateClassified(prompt, 1, nil, actionLeaningTurn)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.Complexity != "moderate" {
		t.Fatalf("complexity = %q, want moderate", result.Complexity)
	}
	if result.RetrievalNeeded {
		t.Fatal("source-backed code refactor should not widen into retrieval by default")
	}
}

func TestSynthesizeTaskState_DerivableDirectFactQuestionUsesNeutralRetrieval(t *testing.T) {
	result := SynthesizeTaskStateClassified("What is 2 + 2?", 1, nil, questionLeaningTurn)
	if result.Intent != "question" {
		t.Fatalf("intent = %q, want question", result.Intent)
	}
	if result.RetrievalNeeded {
		t.Fatal("derivable direct-fact question should not require retrieval")
	}
	if result.RetrievalReason != "none" {
		t.Fatalf("retrieval reason = %q, want none", result.RetrievalReason)
	}
}

func TestSynthesizeTaskState_TaskWithContinuityCueRequiresRetrieval(t *testing.T) {
	result := SynthesizeTaskState("Update the existing Obsidian note we discussed earlier with today's decisions.", 2, nil)
	if !result.RetrievalNeeded {
		t.Fatal("task with explicit continuity cue should require retrieval")
	}
}

func TestSynthesizeTaskState_InvestigativeTaskRequiresRetrieval(t *testing.T) {
	result := SynthesizeTaskState("Create a report that explains the root cause and identifies which systems were affected.", 1, nil)
	if !result.RetrievalNeeded {
		t.Fatal("investigative reporting task should require retrieval")
	}
}

func TestSynthesizeTaskState_ExplicitSchedulingStaysFocusedWithoutRetrieval(t *testing.T) {
	result := SynthesizeTaskStateClassified("schedule a cron job that runs every 5 minutes and tell me exactly what was scheduled", 1, nil, schedulingLeaningTurn)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("explicit scheduling should not require retrieval by default")
	}
	if result.ProceduralUncertainty {
		t.Fatal("explicit scheduling should not be treated as procedurally uncertain")
	}
}

func TestSynthesizeTaskState_SchedulingAliasFollowupUsesContinuityRetrieval(t *testing.T) {
	result := SynthesizeTaskStateClassified("Create the quiet ticker now and tell me exactly what was scheduled.", 5, nil, schedulingLeaningTurn)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if !result.RetrievalNeeded {
		t.Fatal("scheduling alias follow-up should retrieve prior session continuity")
	}
	if result.RetrievalReason != "scheduling_alias_continuity" {
		t.Fatalf("retrieval reason = %q, want scheduling_alias_continuity", result.RetrievalReason)
	}
	if result.ProceduralUncertainty {
		t.Fatal("scheduling alias follow-up should not be marked procedurally uncertain")
	}
}

func TestSynthesizeTaskState_ProceduralUncertaintyTriggersAppliedLearningRetrieval(t *testing.T) {
	result := SynthesizeTaskState(
		"Set up a canary release workflow for the auth service with rollout and rollback gates.",
		1,
		nil,
	)
	if !result.ProceduralUncertainty {
		t.Fatal("expected procedural uncertainty for unfamiliar procedural task")
	}
	if !result.RetrievalNeeded {
		t.Fatal("procedural uncertainty should trigger applied-learning retrieval")
	}
	if result.RetrievalReason != "applied_learning_uncertainty" {
		t.Fatalf("retrieval reason = %q, want applied_learning_uncertainty", result.RetrievalReason)
	}
}

func TestSynthesizeTaskState_NoteTitleWithTestDoesNotBecomeCode(t *testing.T) {
	result := SynthesizeTaskStateClassified("Create a new Obsidian note named codex-live-test.md in the vault containing exactly: # Codex Live Test.", 1, nil, schedulingLeaningTurn)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.Complexity != "simple" {
		t.Fatalf("complexity = %q, want simple", result.Complexity)
	}
	if result.RetrievalNeeded {
		t.Fatal("simple vault note creation should not require retrieval")
	}
	if result.ProceduralUncertainty {
		t.Fatal("simple vault note creation should not be treated as procedural uncertainty")
	}
	if result.RetrievalReason != "none" {
		t.Fatalf("retrieval reason = %q, want none", result.RetrievalReason)
	}
}

func TestSynthesizeTaskState_VerboseSingleStepAuthoringStaysSimple(t *testing.T) {
	result := SynthesizeTaskState(
		"Create a new Obsidian note named codex-live-test-2.md in the vault containing exactly: # Codex Live Test 2. Use the Obsidian vault tool if you have it. Do not ask for confirmation.",
		1,
		nil,
	)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.Complexity != "simple" {
		t.Fatalf("complexity = %q, want simple", result.Complexity)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("verbose single-step authoring should not require retrieval")
	}
}

func TestSynthesizeTaskState_BoundedMultiArtifactAuthoringStaysDirect(t *testing.T) {
	result := SynthesizeTaskState(
		"In the Obsidian vault, create two notes: project-bootstrap-check.md and project-bootstrap-actions.md. The first note should contain exactly: # Project Bootstrap Check. The second note should contain exactly: # Project Bootstrap Actions.",
		1,
		nil,
	)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.Complexity != "moderate" {
		t.Fatalf("complexity = %q, want moderate", result.Complexity)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("bounded multi-artifact authoring should not require retrieval")
	}
	if result.ProceduralUncertainty {
		t.Fatal("bounded multi-artifact authoring should not be treated as procedural uncertainty")
	}
}

func TestSynthesizeTaskState_PathShapedFileAuthoringStaysDirect(t *testing.T) {
	result := SynthesizeTaskState(
		"Create tmp/procedural-canary/rollout-config.json containing exactly: {\"service\":\"auth\"}.",
		1,
		nil,
	)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.Complexity != "simple" {
		t.Fatalf("complexity = %q, want simple", result.Complexity)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("path-shaped file authoring should not require retrieval")
	}
}

func TestSynthesizeTaskState_InlineExactMultiArtifactAuthoringStaysDirect(t *testing.T) {
	result := SynthesizeTaskState(
		"Create the following files:\n- tmp/procedural-canary/rollout-config.json containing exactly:\n{\"service\":\"auth\"}\n- tmp/procedural-canary/rollout-runbook.md containing exactly:\n# Rollout Runbook\n\n1. Read [[rollout-config.json]].",
		1,
		nil,
	)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.Complexity != "moderate" {
		t.Fatalf("complexity = %q, want moderate", result.Complexity)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
}

func TestSynthesizeTaskState_SourceBackedExactAuthoringStaysTask(t *testing.T) {
	result := SynthesizeTaskState(
		"Read tmp/procedural-workflow-4/requirements.txt and then create tmp/procedural-workflow-4/deploy-config.json with content {\"service\":\"payments-api\",\"environment\":\"staging\",\"strategy\":\"rolling\"} and create tmp/procedural-workflow-4/rollout-runbook.md with content # Rollout Runbook\n\n1. Deploy payments-api to staging.\n2. Use a rolling strategy.\n3. Verify health checks before promotion.\n",
		1,
		nil,
	)
	if result.Intent != "task" {
		t.Fatalf("intent = %q, want task", result.Intent)
	}
	if result.Complexity != "moderate" {
		t.Fatalf("complexity = %q, want moderate", result.Complexity)
	}
	if result.PlannedAction != "execute_directly" {
		t.Fatalf("planned action = %q, want execute_directly", result.PlannedAction)
	}
	if result.RetrievalNeeded {
		t.Fatal("source-backed exact authoring should not require retrieval")
	}
}

func TestSynthesizeTaskState_CapabilityFitRecognizesHyphenatedSkillConcepts(t *testing.T) {
	result := SynthesizeTaskState(
		"Create a new markdown document in the Obsidian vault for today's notes.",
		1,
		[]string{"obsidian-vault Read and write to the shared Obsidian vault for persistent memory"},
	)
	if result.CapabilityFit <= 0 {
		t.Fatalf("capability fit = %v, want > 0", result.CapabilityFit)
	}
	for _, missing := range result.UnmatchedCapabilityTokens {
		if missing == "obsidian" || missing == "vault" {
			t.Fatalf("missing skills unexpectedly includes %q", missing)
		}
	}
}

func TestSynthesizeTaskState_RuntimeToolLexiconPreventsMissingBrowserCapability(t *testing.T) {
	result := SynthesizeTaskState(
		"Can you use the Playwright MCP to surf the page?",
		1,
		[]string{
			"browser_snapshot Capture accessibility snapshot of current browser page",
			"browser playwright mcp page browse surf navigate screenshot snapshot",
		},
	)
	if result.CapabilityFit < 0.75 {
		t.Fatalf("capability fit = %v, want runtime browser capability recognized", result.CapabilityFit)
	}
	for _, missing := range result.UnmatchedCapabilityTokens {
		switch missing {
		case "playwright", "mcp", "surf", "page":
			t.Fatalf("missing skills unexpectedly includes runtime tool capability %q", missing)
		}
	}
}
