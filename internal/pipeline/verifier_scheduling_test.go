// Code organization: test file split from verifier_test.go by responsibility (~500-line cap).
package pipeline

import (
	"strings"
	"testing"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/llm"
	"kopos/internal/session"
)

func TestVerifyResponse_PassesWhenScheduledOutputSatisfiesScheduleGoal(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt: "schedule a cron job that runs every 5 minutes and tell me exactly what was scheduled",
		Subgoals: []string{
			"schedule a cron job that runs every 5 minutes",
			"tell me exactly what was scheduled",
		},
	}

	result := VerifyResponse("Created cron job 'periodic-check' with schedule */5 * * * * — runs every 5 minutes. ID: cron-abc123.", ctx)
	if !result.Passed {
		t.Fatalf("expected scheduled output to satisfy cron coverage, got %+v", result.Issues)
	}
}

func TestVerifyResponse_FailsPolicySensitiveAbsoluteAnswerWithoutCanonicalAnchor(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:           "What is the refund policy?",
		PolicySensitive:      true,
		HasCanonicalEvidence: true,
	}

	result := VerifyResponse("Customers definitely always get a full refund within 90 days.", ctx)
	if result.Passed {
		t.Fatal("expected canonical-source verification failure")
	}
}

func TestVerifyResponse_PassesPolicySensitiveAnswerWithCanonicalAnchor(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:           "What is the refund policy?",
		PolicySensitive:      true,
		HasCanonicalEvidence: true,
	}

	result := VerifyResponse("According to the current policy, customers can request a refund within 30 days for unused purchases.", ctx)
	if !result.Passed {
		t.Fatalf("expected canonically anchored policy answer to pass, got %+v", result.Issues)
	}
}

func TestVerifyResponse_FailsFreshnessOverclaim(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:        "What is the latest refund policy?",
		HasFreshnessRisk:  true,
		RequiresFreshness: true,
	}

	result := VerifyResponse("The refund policy is definitely 90 days.", ctx)
	if result.Passed {
		t.Fatal("expected freshness-aware verification failure")
	}
}

func TestVerifyResponse_PassesWhenFreshnessRiskAcknowledged(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:        "What is the latest refund policy?",
		HasFreshnessRisk:  true,
		RequiresFreshness: true,
	}

	result := VerifyResponse("Based on the available evidence, this may be outdated. Please verify against the current policy before acting.", ctx)
	if !result.Passed {
		t.Fatalf("expected freshness-aware caution to pass, got %+v", result.Issues)
	}
}

func TestBuildVerificationContext_PromotesArtifactProofIntoEvidence(t *testing.T) {
	sess := session.New("s-artifact", "a1", "Bot")
	sess.AddUserMessage("Create tmp/out.txt containing exactly hello")
	proof := agenttools.NewArtifactProof("workspace_file", "tmp/out.txt", "hello", false)
	sess.AddToolResultWithMetadata("call-1", "write_file", proof.Output(), proof.Metadata(), false)

	ctx := BuildVerificationContext(sess, nil)
	if len(ctx.ArtifactProofs) != 1 {
		t.Fatalf("artifact proofs = %d, want 1", len(ctx.ArtifactProofs))
	}
	if !ctx.HasCanonicalEvidence {
		t.Fatal("artifact proof should count as canonical evidence")
	}
	if len(ctx.EvidenceItems) == 0 {
		t.Fatal("expected artifact proof evidence item")
	}
}

func TestBuildVerificationContext_PromotesSourceArtifactReadProofIntoEvidence(t *testing.T) {
	sess := session.New("s-read", "a1", "Bot")
	sess.AddUserMessage("Read tmp/in.txt and then create tmp/out.txt containing exactly hello")
	proof := agenttools.NewArtifactReadProof("workspace_file", "tmp/in.txt", "source-data")
	sess.AddToolResultWithMetadata("call-1", "read_file", "source-data", proof.Metadata(), false)

	ctx := BuildVerificationContext(sess, nil)
	if len(ctx.SourceArtifactProofs) != 1 {
		t.Fatalf("source artifact proofs = %d, want 1", len(ctx.SourceArtifactProofs))
	}
	if !ctx.HasCanonicalEvidence {
		t.Fatal("source read proof should count as canonical evidence")
	}
	if len(ctx.EvidenceItems) == 0 {
		t.Fatal("expected source read proof evidence item")
	}
}

func TestBuildVerifierRetryPlan_SourceArtifactUnreadPrefersSourceReadTools(t *testing.T) {
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{
			Code:   "source_artifact_unread",
			Detail: "the response depends on source artifacts that were referenced in the prompt but not read through authoritative tool-backed evidence: tmp/in.txt",
		}},
	}
	ctx := VerificationContext{
		SourceArtifacts: []string{"tmp/in.txt"},
	}
	selected := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
	}

	plan := buildVerifierRetryPlan(result, ctx, selected)
	if !strings.Contains(plan.Message, "reading the prompt-named source artifact") {
		t.Fatalf("retry message = %q, want source-read corrective guidance", plan.Message)
	}
	if plan.CorrectionReason == "" {
		t.Fatal("expected correction reason")
	}
	if len(plan.ToolDefs) != 3 {
		t.Fatalf("tool defs = %d, want 3", len(plan.ToolDefs))
	}
	for _, def := range plan.ToolDefs {
		if def.Function.Name == "recall_memory" {
			t.Fatal("recall_memory should be removed from source-read corrective retry surface")
		}
	}
}

// A generic retry keeps the turn's selected tools: a retry asked to act (for
// example multipart_undercovered) must still be able to call the action tool, or
// it can only restate a claim. The recorded correction plan must name the tools
// the retry really gets. Turn 3c7099a5 logged "without structured tools" while
// the retry ran with the same three tools as the first pass.
func TestBuildVerifierRetryPlan_GenericRetryKeepsSelectedTools(t *testing.T) {
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{
			Code:   "multipart_undercovered",
			Detail: "the response appears to cover 0/2 requested parts",
		}},
	}
	selected := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_memories"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	}

	plan := buildVerifierRetryPlan(result, VerificationContext{}, selected)
	if len(plan.ToolDefs) != len(selected) {
		t.Fatalf("generic verifier retry tool defs = %d, want the %d selected", len(plan.ToolDefs), len(selected))
	}
	summary := formatVerifierRetryCorrectionSummary(plan)
	for _, def := range selected {
		if !strings.Contains(summary, def.Function.Name) {
			t.Fatalf("correction plan %q does not name retry tool %s", summary, def.Function.Name)
		}
	}
	if strings.Contains(summary, "without structured tools") {
		t.Fatalf("correction plan %q claims the retry has no tools", summary)
	}
}

func TestVerifyResponse_AllowsDirectArtifactClaimWhenExactProofOverridesStaleGaps(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:        "Create tmp/out.txt containing exactly hello",
		HasGaps:           true,
		HasContradictions: true,
		ToolResults: []ToolResultEntry{{
			ToolName: "write_file",
			Output:   `{"proof_type":"artifact_write"}`,
			ArtifactProof: func() *agenttools.ArtifactProof {
				p := agenttools.NewArtifactProof("workspace_file", "tmp/out.txt", "hello", false)
				return &p
			}(),
		}},
		ArtifactProofs: []agenttools.ArtifactProof{
			agenttools.NewArtifactProof("workspace_file", "tmp/out.txt", "hello", false),
		},
		ExpectedArtifacts: []ExpectedArtifactSpec{{
			ArtifactKind: "workspace_file",
			Path:         "tmp/out.txt",
			ExactContent: "hello",
		}},
		ArtifactConformance: ArtifactConformance{
			Expected:    []ExpectedArtifactSpec{{ArtifactKind: "workspace_file", Path: "tmp/out.txt", ExactContent: "hello"}},
			MatchedPath: []string{"tmp/out.txt"},
		},
	}

	result := VerifyResponse("I created tmp/out.txt containing exactly hello.", ctx)
	if !result.Passed {
		t.Fatalf("expected exact artifact proof to override stale gaps/contradictions, got %+v", result.Issues)
	}
}

func TestVerifyResponse_AllowsDirectArtifactClaimWhenWithContentPromptExactProofOverridesStaleGaps(t *testing.T) {
	prompt := "Create two files in tmp/procedural-canary-8/ exactly as follows. File 1: rollout-config.json with content:\n{\n  \"service\": \"billing\",\n  \"strategy\": \"canary\",\n  \"steps\": 3\n}\nFile 2: rollout-runbook.md with content:\n# Billing Canary Runbook\n1. Deploy canary to 10% of traffic.\n2. Check error rate and latency for 15 minutes.\n3. If metrics are healthy, advance to 50%.\n4. If metrics regress, roll back immediately."
	configProof := agenttools.NewArtifactProof("workspace_file", "tmp/procedural-canary-8/rollout-config.json", "{\n  \"service\": \"billing\",\n  \"strategy\": \"canary\",\n  \"steps\": 3\n}", false)
	runbookProof := agenttools.NewArtifactProof("workspace_file", "tmp/procedural-canary-8/rollout-runbook.md", "# Billing Canary Runbook\n1. Deploy canary to 10% of traffic.\n2. Check error rate and latency for 15 minutes.\n3. If metrics are healthy, advance to 50%.\n4. If metrics regress, roll back immediately.", false)
	ctx := VerificationContext{
		UserPrompt: prompt,
		HasGaps:    true,
		EvidenceItems: []string{
			"[procedural, 0.70] stale prior note-writing pattern",
		},
		ToolResults: []ToolResultEntry{
			{ToolName: "write_file", Output: configProof.Output(), ArtifactProof: &configProof},
			{ToolName: "write_file", Output: runbookProof.Output(), ArtifactProof: &runbookProof},
		},
		ArtifactProofs: []agenttools.ArtifactProof{configProof, runbookProof},
	}
	contract := ParseArtifactPromptContract(prompt)
	ctx.ExpectedArtifacts = contract.ExpectedOutputs
	ctx.SourceArtifacts = contract.SourceInputs
	ctx.ArtifactConformance = CompareArtifactConformance(ctx.ExpectedArtifacts, ctx.ArtifactProofs)
	if len(ctx.ExpectedArtifacts) != 2 || !ctx.ArtifactConformance.AllExactSatisfied() {
		t.Fatalf("expected exact artifact specs and conformance, got specs=%+v conformance=%+v", ctx.ExpectedArtifacts, ctx.ArtifactConformance)
	}

	result := VerifyResponse("I created rollout-config.json and rollout-runbook.md with the requested content.", ctx)
	if !result.Passed {
		t.Fatalf("expected exact artifact proof to override stale gaps for with-content prompt, got %+v", result.Issues)
	}
}

func TestVerifyResponse_FailsWhenExactArtifactContentMismatches(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt: "Create tmp/out.txt containing exactly hello",
		ExpectedArtifacts: []ExpectedArtifactSpec{{
			ArtifactKind: "workspace_file",
			Path:         "tmp/out.txt",
			ExactContent: "hello",
		}},
		ArtifactProofs: []agenttools.ArtifactProof{
			agenttools.NewArtifactProof("workspace_file", "tmp/out.txt", "goodbye", false),
		},
		ArtifactConformance: ArtifactConformance{
			Expected: []ExpectedArtifactSpec{{ArtifactKind: "workspace_file", Path: "tmp/out.txt", ExactContent: "hello"}},
			Mismatched: []ArtifactContentMismatch{{
				Path:     "tmp/out.txt",
				Expected: "hello",
				Actual:   "goodbye",
				Reason:   "content_mismatch",
			}},
		},
	}

	result := VerifyResponse("I wrote tmp/out.txt.", ctx)
	if result.Passed {
		t.Fatal("expected verification failure on exact-content mismatch")
	}
	if !result.HasIssue("artifact_content_mismatch") {
		t.Fatalf("issues = %+v, want artifact_content_mismatch", result.Issues)
	}
}

func TestVerifyResponse_FailsWhenResponseInventsExtraArtifact(t *testing.T) {
	prompt := "Create two files in tmp/check/ exactly as follows. File 1: alpha.txt with content:\nALPHA\nFile 2: beta.txt with content:\nBETA"
	alpha := agenttools.NewArtifactProof("workspace_file", "tmp/check/alpha.txt", "ALPHA", false)
	beta := agenttools.NewArtifactProof("workspace_file", "tmp/check/beta.txt", "BETA", false)
	ctx := VerificationContext{
		UserPrompt:     prompt,
		ToolResults:    []ToolResultEntry{{ToolName: "write_file", Output: alpha.Output(), ArtifactProof: &alpha}, {ToolName: "write_file", Output: beta.Output(), ArtifactProof: &beta}},
		ArtifactProofs: []agenttools.ArtifactProof{alpha, beta},
	}
	contract := ParseArtifactPromptContract(prompt)
	ctx.ExpectedArtifacts = contract.ExpectedOutputs
	ctx.SourceArtifacts = contract.SourceInputs
	ctx.ArtifactConformance = CompareArtifactConformance(ctx.ExpectedArtifacts, ctx.ArtifactProofs)
	if !ctx.ArtifactConformance.AllExactSatisfied() {
		t.Fatalf("expected exact artifact conformance, got %+v", ctx.ArtifactConformance)
	}

	result := VerifyResponse("I created alpha.txt, beta.txt, and gamma.txt.", ctx)
	if result.Passed {
		t.Fatal("expected verification failure on invented extra artifact")
	}
	if !result.HasIssue("artifact_set_overclaim") {
		t.Fatalf("issues = %+v, want artifact_set_overclaim", result.Issues)
	}
}

func TestVerifyResponse_FailsWhenUnexpectedArtifactWasWritten(t *testing.T) {
	prompt := "Create two files in tmp/check/ exactly as follows. File 1: alpha.txt with content:\nALPHA\nFile 2: beta.txt with content:\nBETA"
	alpha := agenttools.NewArtifactProof("workspace_file", "tmp/check/alpha.txt", "ALPHA", false)
	beta := agenttools.NewArtifactProof("workspace_file", "tmp/check/beta.txt", "BETA", false)
	gamma := agenttools.NewArtifactProof("workspace_file", "tmp/check/gamma.txt", "GAMMA", false)
	ctx := VerificationContext{
		UserPrompt:     prompt,
		ToolResults:    []ToolResultEntry{{ToolName: "write_file", Output: alpha.Output(), ArtifactProof: &alpha}, {ToolName: "write_file", Output: beta.Output(), ArtifactProof: &beta}, {ToolName: "write_file", Output: gamma.Output(), ArtifactProof: &gamma}},
		ArtifactProofs: []agenttools.ArtifactProof{alpha, beta, gamma},
	}
	contract := ParseArtifactPromptContract(prompt)
	ctx.ExpectedArtifacts = contract.ExpectedOutputs
	ctx.SourceArtifacts = contract.SourceInputs
	ctx.ArtifactConformance = CompareArtifactConformance(ctx.ExpectedArtifacts, ctx.ArtifactProofs)
	if len(ctx.ArtifactConformance.Unexpected) != 1 {
		t.Fatalf("expected one unexpected proof, got %+v", ctx.ArtifactConformance)
	}

	result := VerifyResponse("I created alpha.txt, beta.txt, and gamma.txt.", ctx)
	if result.Passed {
		t.Fatal("expected verification failure on unexpected artifact write")
	}
	if !result.HasIssue("artifact_unexpected_write") {
		t.Fatalf("issues = %+v, want artifact_unexpected_write", result.Issues)
	}
}

func TestVerifyResponse_AllowsInspectionListingWithoutArtifactContract(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:    "What's in your vault right now?",
		Intent:        "task",
		PlannedAction: "execute_directly",
		ToolResults: []ToolResultEntry{
			{
				ToolName: "list_directory",
				Output:   "alpha.txt\nbeta.txt\ngamma.txt",
			},
		},
	}
	result := VerifyResponse("The vault currently contains alpha.txt, beta.txt, and gamma.txt.", ctx)
	if result.HasIssue("artifact_set_overclaim") {
		t.Fatalf("issues = %+v, did not expect artifact_set_overclaim", result.Issues)
	}
}

func TestVerifyResponse_AllowsCodeFolderInspectionListingWithInspectionEvidence(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:       "What are the ten most recently updated projects in my code folder?",
		Intent:           "task",
		PlannedAction:    "execute_directly",
		InspectionProofs: []agenttools.InspectionProof{agenttools.NewInspectionProof("directory_listing", "list_directory", "/Users/operator/code", 10)},
		ToolResults: []ToolResultEntry{{ToolName: "list_directory", Output: "claude/\nkopos/\nkopos-site/\n", Inspection: func() *agenttools.InspectionProof {
			p := agenttools.NewInspectionProof("directory_listing", "list_directory", "/Users/operator/code", 3)
			return &p
		}()}},
	}
	result := VerifyResponse("The ten most recently updated projects include `claude/`, `kopos/`, and `kopos-site/`.", ctx)
	if result.HasIssue("artifact_set_overclaim") {
		t.Fatalf("issues = %+v, did not expect artifact_set_overclaim", result.Issues)
	}
}

func TestVerifyResponse_AllowsTruthfulSourceArtifactReference(t *testing.T) {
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
	result := VerifyResponse("I read requirements.txt and created deploy-config.json and rollout-runbook.md.", ctx)
	if result.HasIssue("artifact_set_overclaim") {
		t.Fatalf("issues = %+v, did not expect artifact_set_overclaim", result.Issues)
	}
}
