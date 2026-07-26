// Code organization: test file split from verifier_test.go by responsibility (~500-line cap).
package pipeline

import (
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/session"
)

func TestVerifyResponse_FailsWhenSourceArtifactWasNotRead(t *testing.T) {
	prompt := "Read tmp/procedural-workflow-1/requirements.txt, then create exactly two files in tmp/procedural-workflow-1/: deploy-config.json with content:\n{}\nFile 2: rollout-runbook.md with content:\n# Runbook"
	config := agenttools.NewArtifactProof("workspace_file", "tmp/procedural-workflow-1/deploy-config.json", "{}", false)
	runbook := agenttools.NewArtifactProof("workspace_file", "tmp/procedural-workflow-1/rollout-runbook.md", "# Runbook", false)
	contract := ParseArtifactPromptContract(prompt)
	ctx := VerificationContext{
		UserPrompt:        prompt,
		ToolResults:       []ToolResultEntry{{ToolName: "write_file", Output: config.Output(), ArtifactProof: &config}, {ToolName: "write_file", Output: runbook.Output(), ArtifactProof: &runbook}},
		ArtifactProofs:    []agenttools.ArtifactProof{config, runbook},
		ExpectedArtifacts: contract.ExpectedOutputs,
		SourceArtifacts:   contract.SourceInputs,
	}
	ctx.ArtifactConformance = CompareArtifactConformance(ctx.ExpectedArtifacts, ctx.ArtifactProofs)
	ctx.SourceConformance = CompareSourceArtifactConformance(ctx.SourceArtifacts, nil)

	result := VerifyResponse("I created deploy-config.json and rollout-runbook.md based on requirements.txt.", ctx)
	if result.Passed {
		t.Fatal("expected verification failure when source artifact was not read")
	}
	if !result.HasIssue("source_artifact_unread") {
		t.Fatalf("issues = %+v, want source_artifact_unread", result.Issues)
	}
}

func TestBuildVerificationContext_ExtractsEvidenceItems(t *testing.T) {
	sess := session.New("s1", "a1", "Bot")
	sess.AddUserMessage("Find the root cause and identify the affected systems.")
	sess.SetMemoryContext("[Active Memory]\n\n[Retrieved Evidence]\n1. [semantic, 0.90] Billing service cache invalidation failed\n2. [relationship, 0.80] Billing Service depends_on Ledger Service\n\n[Gaps]\n- No relevant procedures or workflows found")

	ctx := BuildVerificationContext(sess, nil)
	if len(ctx.EvidenceItems) != 2 {
		t.Fatalf("expected 2 evidence items, got %+v", ctx.EvidenceItems)
	}
	if ctx.EvidenceItems[0] == "" || ctx.EvidenceItems[1] == "" {
		t.Fatalf("expected non-empty evidence items, got %+v", ctx.EvidenceItems)
	}
}

func TestVerifyResponse_FailsWhenAnsweredSubgoalLacksEvidenceSupport(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt: "Find the root cause and identify affected systems",
		Subgoals: []string{
			"find the root cause",
			"identify affected systems",
		},
		EvidenceItems: []string{
			"Billing service cache invalidation failed after deploy",
		},
	}

	result := VerifyResponse("The root cause was a stale billing cache, and the affected systems were billing and ledger.", ctx)
	if result.Passed {
		t.Fatal("expected unsupported evidence failure")
	}
	if len(result.Issues) == 0 || result.Issues[len(result.Issues)-1].Code != "unsupported_subgoal" {
		t.Fatalf("expected unsupported_subgoal issue, got %+v", result.Issues)
	}
}

func TestVerifyResponse_FailsWhenReversedAffectedSystemsGoalLacksEvidenceSupport(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt: "What was the root cause, and which systems were affected?",
		Subgoals: []string{
			"what was the root cause",
			"which systems were affected",
		},
		EvidenceItems: []string{
			"Billing service cache invalidation failed after deploy",
		},
	}

	result := VerifyResponse("The root cause was a stale billing cache, and the affected systems were billing and ledger.", ctx)
	if result.Passed {
		t.Fatal("expected unsupported evidence failure for reversed affected-systems phrasing")
	}
	if len(result.Issues) == 0 || result.Issues[len(result.Issues)-1].Code != "unsupported_subgoal" {
		t.Fatalf("expected unsupported_subgoal issue, got %+v", result.Issues)
	}
}

func TestBuildVerificationContext_ExtractsExecutiveSections(t *testing.T) {
	sess := session.New("s1", "a1", "Bot")
	sess.AddUserMessage("Is the rollout blocked by legal review?")
	sess.SetMemoryContext("[Active Memory]\n\n[Working State]\nExecutive State:\nTask: t-1\n" +
		"Plan:\n- Investigate auth outage\n" +
		"Unresolved questions:\n- is rollout blocked by legal?\n" +
		"Stopping criteria:\n- ship PR with tests (all tests green)\n" +
		"\n[Retrieved Evidence]\n1. [semantic, 0.9] deploy doc\n")

	ctx := BuildVerificationContext(sess, nil)
	if len(ctx.UnresolvedQuestions) != 1 {
		t.Fatalf("expected 1 unresolved question, got %+v", ctx.UnresolvedQuestions)
	}
	if len(ctx.StoppingCriteria) != 1 {
		t.Fatalf("expected 1 stopping criterion, got %+v", ctx.StoppingCriteria)
	}
	if ctx.StoppingCriteria[0] != "ship PR with tests" {
		t.Fatalf("expected stopping criterion to strip payload parenthetical, got %q", ctx.StoppingCriteria[0])
	}
}

func TestVerifyResponse_FailsWhenUnresolvedQuestionAbandoned(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:          "Is the rollout blocked by legal review?",
		UnresolvedQuestions: []string{"is rollout blocked by legal"},
	}
	// Response ignores the legal-rollout question entirely.
	result := VerifyResponse("The deploy pipeline is green and the build artifact is ready.", ctx)
	if result.Passed {
		t.Fatalf("expected abandoned-question failure, got pass")
	}
	if !hasIssue(result, "abandoned_unresolved_question") {
		t.Fatalf("expected abandoned_unresolved_question issue, got %+v", result.Issues)
	}
}

func TestVerifyResponse_FailsWhenStoppingCriteriaUnmet(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:       "Are we ready to ship?",
		StoppingCriteria: []string{"ship a PR with tests"},
	}
	result := VerifyResponse("Task complete. We are done.", ctx)
	if result.Passed {
		t.Fatalf("expected stopping-criteria failure, got pass")
	}
	if !hasIssue(result, "stopping_criteria_unmet") {
		t.Fatalf("expected stopping_criteria_unmet issue, got %+v", result.Issues)
	}
}

func TestVerificationRetryMessage_IncludesProofAndContradictionGuidance(t *testing.T) {
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{
			{Code: "unresolved_contradicted_claim", Detail: "conflicting evidence was not reconciled"},
			{Code: "proof_obligation_unmet", Detail: "high-risk claims were not anchored"},
		},
		ClaimAudits: []ClaimAudit{
			{
				Sentence:     "The refund window is always 30 days.",
				Certainty:    CertaintyAbsolute.String(),
				Contested:    true,
				MissingProof: []string{"canonical_anchor", "contradiction_resolution"},
				IssueCode:    "proof_obligation_unmet",
			},
		},
	}

	msg := result.RetryMessage()
	if !strings.Contains(msg, "reconcile contested evidence") {
		t.Fatalf("expected contradiction guidance in retry message, got %q", msg)
	}
	if !strings.Contains(msg, "anchor each high-risk claim") {
		t.Fatalf("expected proof guidance in retry message, got %q", msg)
	}
}

func TestVerifyResponse_PassesWhenStoppingCriteriaAddressed(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:       "Are we ready to ship?",
		StoppingCriteria: []string{"ship a PR with tests"},
	}
	result := VerifyResponse("Task complete. The PR is ready and the tests all pass.", ctx)
	if !result.Passed {
		t.Fatalf("expected criteria-addressed response to pass, got %+v", result.Issues)
	}
}

func TestVerifyResponse_PassesWhenAnsweredSubgoalsAreEvidenceSupported(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt: "Find the root cause and identify affected systems",
		Subgoals: []string{
			"find the root cause",
			"identify affected systems",
		},
		EvidenceItems: []string{
			"Billing service cache invalidation failed after deploy",
			"Billing Service depends_on Ledger Service",
		},
	}

	result := VerifyResponse("The root cause was a stale billing cache, and the affected systems were billing and ledger.", ctx)
	if !result.Passed {
		t.Fatalf("expected evidence-supported response to pass, got %+v", result.Issues)
	}
}

func TestVerifyResponse_PassesConciseArtifactBackedReportCompletion(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:    "Generate a report on all development projects in my code directory including project path, project name, project languages, project first edit date, project last edit date, and whether the project is out of date with the remote origin repo and in which direction. Order it by last edit date descending and write the report as a new document to my obsidian vault on my desktop.",
		PlannedAction: "execute_directly",
		Subgoals: []string{
			"project path",
			"project name",
			"project language(s)",
			"project first edit date",
			"project last edit date",
			"whether the project is out of date with the remote origin repo and in which direction",
		},
		ArtifactProofs: []agenttools.ArtifactProof{{
			ProofType:            "artifact_write",
			ArtifactKind:         "file",
			Path:                 "/Users/operator/Desktop/My Vault/development_projects_report.md",
			Bytes:                2048,
			ContentSHA256:        "abc123",
			ExactContentIncluded: false,
		}},
		EvidenceItems: []string{
			"project inventory gathered from /Users/operator/code",
			"written report saved to /Users/operator/Desktop/My Vault/development_projects_report.md",
		},
	}

	result := VerifyResponse("The report has been generated and saved to your Desktop vault as development_projects_report.md.", ctx)
	if !result.Passed {
		t.Fatalf("expected concise artifact-backed completion to pass, got %+v", result.Issues)
	}
	if result.HasIssue("subgoal_coverage") {
		t.Fatalf("did not expect subgoal_coverage, got %+v", result.Issues)
	}
}

func TestVerifyResponse_RejectsPlaceholderPublicDossierArtifact(t *testing.T) {
	proof := agenttools.NewArtifactProof(
		"obsidian_note",
		"Jordan Kessler - Public Dossier.md",
		"# Dossier\n\n- Public Profile: [Profile Name] (if publicly available)\n",
		false,
	).WithResolvedPath("/Users/operator/Desktop/My Vault/Jordan Kessler - Public Dossier.md")
	ctx := VerificationContext{
		UserPrompt:     "Using only publically available information, produce as detailed and accurate a dossier of me as possible and write it to my obsidian vault at /Users/operator/Desktop/My Vault",
		ToolResults:    []ToolResultEntry{{ToolName: "obsidian_write", Output: proof.Output(), ArtifactProof: &proof}},
		ArtifactProofs: []agenttools.ArtifactProof{proof},
	}

	result := VerifyResponse("The dossier has been written to your Obsidian vault.", ctx)
	if !result.HasIssue("artifact_placeholder_content") {
		t.Fatalf("issues = %+v, want artifact_placeholder_content", result.Issues)
	}
	if !strings.Contains(result.RetryMessage(), "do not finalize a public-information artifact that still contains placeholders") {
		t.Fatalf("retry message = %q", result.RetryMessage())
	}
}

func TestVerifyResponse_RejectsArtifactTopicDrift(t *testing.T) {
	proof := agenttools.NewArtifactProof(
		"obsidian_note",
		"Ideas/Memory-Backed Slack Teammate.md",
		"# Memory-Backed Slack Teammate\n\nA startup pitch about a Slack teammate.",
		false,
	).WithResolvedPath("/Users/operator/Desktop/My Vault/Ideas/Memory-Backed Slack Teammate.md")
	ctx := VerificationContext{
		UserPrompt:     "Capture the Acme interview prep based on my agent workflows whitepaper in a markdown document in my Obsidian vault.",
		ToolResults:    []ToolResultEntry{{ToolName: "obsidian_write", Output: proof.Output(), ArtifactProof: &proof}},
		ArtifactProofs: []agenttools.ArtifactProof{proof},
	}

	result := VerifyResponse("Wrote Ideas/Memory-Backed Slack Teammate.md.", ctx)
	if !result.HasIssue("artifact_topic_drift") {
		t.Fatalf("issues = %+v, want artifact_topic_drift", result.Issues)
	}
}

func TestVerifyResponse_AllowsArtifactTopicMatch(t *testing.T) {
	proof := agenttools.NewArtifactProof(
		"obsidian_note",
		"Ideas/Acme Interview Prep - Agent Workflows.md",
		"# Acme Interview Prep\n\nAgent workflows talking points.",
		false,
	).WithResolvedPath("/Users/operator/Desktop/My Vault/Ideas/Acme Interview Prep - Agent Workflows.md")
	ctx := VerificationContext{
		UserPrompt:     "Capture the Acme interview prep based on my agent workflows whitepaper in a markdown document in my Obsidian vault.",
		ToolResults:    []ToolResultEntry{{ToolName: "obsidian_write", Output: proof.Output(), ArtifactProof: &proof}},
		ArtifactProofs: []agenttools.ArtifactProof{proof},
	}

	result := VerifyResponse("Wrote Ideas/Acme Interview Prep - Agent Workflows.md.", ctx)
	if result.HasIssue("artifact_topic_drift") {
		t.Fatalf("unexpected topic drift issue: %+v", result.Issues)
	}
}

func TestVerifyResponse_MixedOutputTurnStillRequiresChatCoverage(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:    "Generate a report on all development projects in my code directory, write it to my desktop vault, and also summarize the top three most recently updated projects here in chat.",
		PlannedAction: "execute_directly",
		Subgoals: []string{
			"project path",
			"project name",
			"project language(s)",
			"project first edit date",
			"project last edit date",
			"whether the project is out of date with the remote origin repo and in which direction",
			"summarize the top three most recently updated projects here in chat",
		},
		ArtifactProofs: []agenttools.ArtifactProof{{
			ProofType:            "artifact_write",
			ArtifactKind:         "file",
			Path:                 "/Users/operator/Desktop/My Vault/development_projects_report.md",
			Bytes:                2048,
			ContentSHA256:        "abc123",
			ExactContentIncluded: false,
		}},
		EvidenceItems: []string{
			"project inventory gathered from /Users/operator/code",
			"written report saved to /Users/operator/Desktop/My Vault/development_projects_report.md",
		},
	}

	result := VerifyResponse("The report has been generated and saved to your Desktop vault as development_projects_report.md.", ctx)
	if result.Passed {
		t.Fatalf("expected mixed-output turn to fail coverage, got pass")
	}
	if !result.HasIssue("subgoal_coverage") {
		t.Fatalf("expected subgoal_coverage, got %+v", result.Issues)
	}
}

func TestVerifyResponse_DoesNotStripStatusOnSocialTurn(t *testing.T) {
	// #9 (answer-fidelity): a status-bearing answer on a social-classified turn must
	// NOT be flagged off_topic_social_turn — that flag drove a verifier retry which
	// revised the truthful status back OUT (a false "everything's fine"). Suppression
	// belongs at generation (the Conversation Mode directive), never as a post-hoc
	// strip of content the model already produced.
	ctx := VerificationContext{
		UserPrompt: "What's the good word?",
		Intent:     "conversational",
	}
	result := VerifyResponse("The good word is that the vault is still locked and the workspace remains sandboxed.", ctx)
	if hasIssue(result, "off_topic_social_turn") {
		t.Fatalf("operational status on a social turn must not be flagged/stripped (#9); got %+v", result.Issues)
	}
}

func TestVerifyResponse_AllowsNormalGreetingOnSocialTurn(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt: "What's the good word?",
		Intent:     "conversational",
	}
	result := VerifyResponse("Not much, just saying hello back. What can I help you with?", ctx)
	if !result.Passed {
		t.Fatalf("expected normal social reply to pass, got %+v", result.Issues)
	}
}

// #9: the off_topic_social_turn-specific retry message (which instructed the model to
// strip operational status) was removed — the framework no longer revises produced
// status out. A status answer on a social turn is no longer flagged at all (see
// TestVerifyResponse_DoesNotStripStatusOnSocialTurn), so there is no such retry to pin.
