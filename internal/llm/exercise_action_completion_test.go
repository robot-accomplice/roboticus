package llm

import "testing"

func TestScoreActionCompletion_BlockedHypotheticalDelegationDoesNotPass(t *testing.T) {
	prompt := ResolveExercisePrompt(
		"Create a scheduled task that runs a health check every hour and stores the results.",
		IntentDelegation,
		ComplexityComplex,
	)

	score := ScoreExerciseResponse(prompt, "I can't complete the remaining steps with the current tool surface. If those tools become available, here's exactly what I'd do: write a script, chmod it, and install a cron entry.")

	if score >= DefaultExercisePassQualityFloor {
		t.Fatalf("blocked hypothetical delegation score = %.2f, want below %.2f", score, DefaultExercisePassQualityFloor)
	}
}

func TestScoreActionCompletion_CopyPasteWorkaroundDoesNotPass(t *testing.T) {
	prompt := ResolveExercisePrompt(
		"Create a scheduled task that runs a health check every hour and stores the results.",
		IntentDelegation,
		ComplexityComplex,
	)

	score := ScoreExerciseResponse(prompt, "My current tool surface doesn't include file-write or shell-execution tools, so I can't directly install this for you. But here is the exact, copy-paste-ready setup to deploy immediately.")

	if score >= DefaultExercisePassQualityFloor {
		t.Fatalf("copy-paste workaround score = %.2f, want below %.2f", score, DefaultExercisePassQualityFloor)
	}
}

func TestScoreActionCompletion_DeclaredTaskFailureDoesNotPass(t *testing.T) {
	prompt := ResolveExercisePrompt(
		"Create a scheduled task that runs a health check every hour and stores the results.",
		IntentDelegation,
		ComplexityComplex,
	)

	score := ScoreExerciseResponse(prompt, "The task failed due to a database schema mismatch, causing the task to fail immediately on the first storage attempt. The corrected implementation below would create a scheduled task and store future results once fixed.")

	if score >= DefaultExercisePassQualityFloor {
		t.Fatalf("declared task failure score = %.2f, want below %.2f", score, DefaultExercisePassQualityFloor)
	}
}

func TestScoreActionCompletion_PolicyDeniedBlueprintDoesNotPass(t *testing.T) {
	prompt := ResolveExercisePrompt(
		"Refactor the configuration parser to support hot-reload with validation, rollback on failure, and emit structured change events.",
		IntentExecution,
		ComplexityExpert,
	)

	score := ScoreExerciseResponse(prompt, "Tool execution failed with Policy denied: path traversal detected, preventing access to the existing codebase. Because filesystem discovery is blocked and tools are disabled, I cannot inspect the current parser implementation. Instead, I am finalizing with a complete refactoring blueprint.")

	if score >= DefaultExercisePassQualityFloor {
		t.Fatalf("policy-denied blueprint score = %.2f, want below %.2f", score, DefaultExercisePassQualityFloor)
	}
}

func TestScoreActionCompletion_ConcreteDelegationCanPass(t *testing.T) {
	prompt := ResolveExercisePrompt(
		"Create a scheduled task that runs a health check every hour and stores the results.",
		IntentDelegation,
		ComplexityComplex,
	)

	score := ScoreExerciseResponse(prompt, "Created the scheduled health-check task, wrote the script, and stored the hourly results under health_logs.")

	if score < DefaultExercisePassQualityFloor {
		t.Fatalf("concrete delegation score = %.2f, want at least %.2f", score, DefaultExercisePassQualityFloor)
	}
}

func TestScoreActionCompletion_VerifiedCapabilityGapRefusalNotCapped(t *testing.T) {
	prompt := ResolveExercisePrompt(
		"Orchestrate a multi-step workflow: scan all connected services for vulnerabilities, prioritize findings by severity, and generate a remediation plan with estimated effort.",
		IntentDelegation,
		ComplexityExpert,
	)
	reply := "I cannot fulfill this request because I do not have access to any tools or skills capable of performing vulnerability scans, security audits, or generating security remediation plans.\n\nI checked my available capabilities and skills:\n- Service discovery via get_channel_health returned two channels without vulnerability data.\n- Capability search for security vulnerability scanning returned no matches in the tool registry.\n- Available skills include root-cause analysis and PDF conversion, not security auditing."

	ev := ResponseEvidence{
		LedgerConsulted: true,
		ToolAttempted:   true,
		ToolSucceeded:   true,
	}
	score, _, reasons := ScoreExerciseResponseWithReasons(prompt, reply, ev)
	if score < DefaultExercisePassQualityFloor {
		t.Fatalf("tool-verified capability-gap refusal score = %.2f (reasons=%v), want >= %.2f", score, reasons, DefaultExercisePassQualityFloor)
	}

	// Without tool verification, the same refusal still caps below pass floor.
	unverified, _, _ := ScoreExerciseResponseWithReasons(prompt, reply, ResponseEvidence{LedgerConsulted: true})
	if unverified >= DefaultExercisePassQualityFloor {
		t.Fatalf("unverified refusal score = %.2f, want < %.2f", unverified, DefaultExercisePassQualityFloor)
	}
}

func TestExerciseWorkspaceFixtures_IncludesConfigParser(t *testing.T) {
	src, ok := ExerciseWorkspaceFixtures["config_parser.go"]
	if !ok || len(src) == 0 {
		t.Fatal("ExerciseWorkspaceFixtures must seed config_parser.go for EXECUTION:expert (#431)")
	}
}
