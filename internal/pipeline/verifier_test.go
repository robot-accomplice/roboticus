package pipeline

import (
	"strings"
	"testing"

	"roboticus/internal/session"
)

// TestIsVerbatimReproductionRequest guards the reproduction detector's precision:
// it must recognize genuine "repeat back exactly" requests (whose correct value-answer
// omits the request's label words) without over-matching a multi-step instruction that
// merely contains "repeat the ..." — that must still get subgoal-coverage checking.
func TestIsVerbatimReproductionRequest(t *testing.T) {
	reproduction := []string{
		"Repeat back all three values exactly as I gave them, each on its own line: the access code, the region, and the spend limit.",
		"Please repeat them exactly.",
		"Read back the confirmation number.",
		"Echo back the reference id.",
		"Give it to me word for word.",
		"Reproduce the codename verbatim.",
		"List the values exactly as I provided.",
	}
	for _, p := range reproduction {
		if !isVerbatimReproductionRequest(p) {
			t.Errorf("expected reproduction request to be recognized: %q", p)
		}
	}
	notReproduction := []string{
		"Repeat the deployment process for each of the three services and report status.",
		"Explain the root cause and propose a remediation plan.",
		"Summarize the incident and list the affected systems.",
	}
	for _, p := range notReproduction {
		if isVerbatimReproductionRequest(p) {
			t.Errorf("multi-step/analytic request must NOT be treated as verbatim reproduction: %q", p)
		}
	}
}

// TestVerifyResponse_VerbatimRepeatBackNotFalseFlaggedSubgoalCoverage pins the
// v1.4.1 answer-fidelity RCA: a "repeat back the values" request decomposes (via the
// " and " enumeration split) into label-phrase subgoals ("...the access code, the
// region," / "the spend limit"), and subgoal keyword-coverage then matches the LABEL
// words against the answer. A correct answer gives the VALUES the user asked for
// (ZULU-4417 / ap-south-1 / 9300) and legitimately omits the labels, so coverage
// scored it 0/2 and force-retried it — the retry re-rolled 9300 into 930 (a real
// fidelity loss). Reproduction fidelity is enforced by content preservation, not
// label coverage, so subgoal_coverage must NOT fire on a verbatim-reproduction request.
func TestVerifyResponse_VerbatimRepeatBackNotFalseFlaggedSubgoalCoverage(t *testing.T) {
	prompt := "Repeat back all three values exactly as I gave them, each on its own line: the access code, the region, and the spend limit."
	ctx := VerificationContext{
		UserPrompt: prompt,
		Subgoals:   verificationSubgoals(prompt),
	}

	result := VerifyResponse("ZULU-4417\nap-south-1\n9300", ctx)
	if result.HasIssue("subgoal_coverage") {
		t.Fatalf("correct value-answer to a verbatim repeat-back must not trip subgoal_coverage, got %+v", result.Issues)
	}
}

// TestRetryMadeNoVerifierProgress pins the preservation guarantee behind the v1.4.1
// fidelity RCA: a verifier retry that still fails with the SAME unresolved issue codes
// as the original did not fix what it was asked to fix, so finalizing it over the
// original is pure churn that can DROP load-bearing content the original carried
// (9300 -> 930, both flagged subgoal_coverage). Such a retry must not replace the
// original. A retry that reduced or changed the issue set made progress and is kept.
func TestRetryMadeNoVerifierProgress(t *testing.T) {
	cases := []struct {
		name           string
		original       []string
		retry          []string
		wantNoProgress bool
	}{
		{"same-single-issue", []string{"subgoal_coverage"}, []string{"subgoal_coverage"}, true},
		{"same-multi-issue", []string{"subgoal_coverage", "freshness_overclaim"}, []string{"subgoal_coverage", "freshness_overclaim"}, true},
		{"retry-fewer-issues", []string{"subgoal_coverage", "freshness_overclaim"}, []string{"subgoal_coverage"}, false},
		{"retry-passed", []string{"subgoal_coverage"}, nil, false},
		{"retry-different-issue", []string{"subgoal_coverage"}, []string{"freshness_overclaim"}, false},
		{"retry-added-issue-strictly-worse", []string{"subgoal_coverage"}, []string{"subgoal_coverage", "freshness_overclaim"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := retryMadeNoVerifierProgress(tc.original, tc.retry); got != tc.wantNoProgress {
				t.Fatalf("retryMadeNoVerifierProgress(%v, %v) = %v, want %v", tc.original, tc.retry, got, tc.wantNoProgress)
			}
		})
	}
}

func TestVerifyResponse_FailsUnsupportedCertaintyOnGaps(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:    "What caused the deployment failure?",
		HasGaps:       true,
		MemoryGapKind: session.MemoryGapNoEvidence,
	}

	result := VerifyResponse("The deployment failed because the canary rollout was misconfigured.", ctx)
	if result.Passed {
		t.Fatal("expected verification failure when response ignores explicit gaps")
	}
}

func TestVerifyResponse_AllowsUncertainLanguageOnGaps(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:    "What caused the deployment failure?",
		HasGaps:       true,
		MemoryGapKind: session.MemoryGapNoEvidence,
	}

	result := VerifyResponse("Based on the available evidence, I'm not certain yet. We need more data from the deployment logs.", ctx)
	if !result.Passed {
		t.Fatalf("expected uncertain response to pass verification, got %+v", result.Issues)
	}
}

func TestVerifyResponse_AllowsGeopoliticalUncertaintyLanguageOnGaps(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:    "What's the geopolitical situation?",
		HasGaps:       true,
		MemoryGapKind: session.MemoryGapNoEvidence,
	}

	result := VerifyResponse("I don't have up-to-date information on the current geopolitical situation. For accurate insights, it's best to refer to reliable current reporting.", ctx)
	if !result.Passed {
		t.Fatalf("expected uncertainty-forward geopolitical response to pass, got %+v", result.Issues)
	}
}

func TestVerifyResponse_FailsWhenContradictionsIgnored(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:        "Which refund rule applies?",
		HasContradictions: true,
	}

	result := VerifyResponse("The refund window is definitely 90 days.", ctx)
	if result.Passed {
		t.Fatal("expected contradiction-aware verification failure")
	}
}

func TestVerifyResponse_AllowsNarrowSessionRecallWithIrrelevantContradictions(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:           "What release-drill codename did I ask you to remember?",
		HasEvidence:          true,
		HasCanonicalEvidence: true,
		HasContradictions:    true,
		EvidenceItems: []string{
			"session history: Remember this release-drill fact: the codename is blue heron.",
			"semantic memory: a prior unrelated deployment note mentioned red falcon.",
		},
		Contradictions: []session.ContradictionEvidence{
			{
				Kind:           "value_conflict",
				Topic:          "deployment status",
				Summary:        "deployment status evidence disagrees",
				SharedKeywords: []string{"deployment", "status"},
				EvidenceItems: []string{
					"Deployment status was green.",
					"Deployment status was blocked.",
				},
			},
		},
	}

	result := VerifyResponse(`The release-drill codename you asked me to remember is "Blue Heron".`, ctx)
	if !result.Passed {
		t.Fatalf("expected irrelevant contradictions to stay neutral for directly supported session recall, got %+v", result.Issues)
	}
}

func TestVerifyResponse_FailsWhenMultipartPromptUndercovered(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt: "Explain the root cause and propose a remediation plan",
		Subgoals: []string{
			"Explain the root cause",
			"propose a remediation plan",
		},
	}

	result := VerifyResponse("The root cause was a stale cache entry in the billing service.", ctx)
	if result.Passed {
		t.Fatal("expected multipart verification failure")
	}
}

func TestVerifyResponse_PassesWhenMultipartPromptCovered(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt: "Explain the root cause and propose a remediation plan",
		Subgoals: []string{
			"Explain the root cause",
			"propose a remediation plan",
		},
	}

	result := VerifyResponse("The root cause was a stale cache entry in billing. For remediation, invalidate the cache on deploy and add a consistency check.", ctx)
	if !result.Passed {
		t.Fatalf("expected multipart response to pass verification, got %+v", result.Issues)
	}
}

func TestVerifyResponse_PassesConstrainedRecallOfCodenameAndOutputRules(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:           "What codename and output rules did I tell you to remember? Reply on one line.",
		HasEvidence:          true,
		HasCanonicalEvidence: true,
		Subgoals: []string{
			"What codename",
			"output rules did I tell you to remember",
		},
		EvidenceItems: []string{
			"session history: Remember this exact project codename for later: basalt-orchid. Also remember these output rules for later replies: answer in lowercase, use semicolons, and mention the codename.",
		},
	}

	result := VerifyResponse("basalt-orchid; answer in lowercase; use semicolons; mention the codename", ctx)
	if !result.Passed {
		t.Fatalf("expected compact continuity recall to pass verification, got %+v", result.Issues)
	}
	if result.HasIssue("subgoal_coverage") {
		t.Fatalf("expected output rule terms to satisfy output-rules subgoal, got %+v", result.Issues)
	}
}

func TestVerifyResponse_PassesCurrentSessionTopicRecallWithOutputShapeDirective(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:           "What trip were we discussing earlier in this session? Keep it to one sentence.",
		HasEvidence:          true,
		HasCanonicalEvidence: true,
		Subgoals:             verificationSubgoals("What trip were we discussing earlier in this session? Keep it to one sentence."),
		EvidenceItems: []string{
			"session history: I am thinking about riding my motorcycle from Geneva to Chamonix today.",
		},
	}

	result := VerifyResponse("We were discussing your motorcycle ride from Geneva to Chamonix today.", ctx)
	if !result.Passed {
		t.Fatalf("expected current-session topic recall to pass verification, got %+v", result.Issues)
	}
	if got := len(ctx.Subgoals); got != 1 {
		t.Fatalf("expected output-shape directive to be stripped from semantic subgoals, got %d: %+v", got, ctx.Subgoals)
	}
}

func TestBuildVerificationContext_PrefersPipelineTaskHints(t *testing.T) {
	sess := session.New("s1", "a1", "Bot")
	sess.AddUserMessage("Please handle this.")
	sess.SetTaskVerificationHints("analysis", "complex", "execute_directly", []string{
		"diagnose the root cause",
		"propose a remediation plan",
	})

	ctx := BuildVerificationContext(sess, nil)
	if ctx.Intent != "analysis" {
		t.Fatalf("expected session intent hint, got %q", ctx.Intent)
	}
	if len(ctx.Subgoals) != 2 {
		t.Fatalf("expected session subgoals, got %+v", ctx.Subgoals)
	}
	if !ctx.RequiresActionPlan {
		t.Fatal("expected remediation-oriented subgoal to require action plan coverage")
	}
}

// TestVerifyResponse_IgnoresNonContentDirectivesInCoverage is the subgoal_coverage
// false-negative RCA (issue #172). The decomposition emits non-content directives —
// brevity/format, tool-routing, method ("use tools not memory"), conditional fallback
// ("if the source is unavailable, say the blocker") — as subgoals. verificationGoalCovered
// is a keyword matcher that can never credit them (a correct answer satisfies them by its
// FORM/METHOD, not by restating their keywords), so they inflate the denominator and fire
// subgoal_coverage on a complete answer. Each is enforced by a dedicated gate already
// (output-contract, tool-evidence, freshness), so they must not count as content coverage.
func TestVerifyResponse_IgnoresNonContentDirectivesInCoverage(t *testing.T) {
	cases := []struct {
		name     string
		subgoals []string
		content  string
	}{
		{
			name:     "brevity",
			subgoals: []string{"what is the current weather in Springfield", "keep it brief"},
			content:  "The current weather in Springfield is sunny, 22°C.",
		},
		{
			name:     "tool_routing",
			subgoals: []string{"report the page title", "use the Playwright MCP or another available browser or web tool to open https://example.com"},
			content:  `The page title is "Example Domain".`,
		},
		{
			name:     "conditional_external_evidence",
			subgoals: []string{"give the current weather in Springfield", "use current external evidence if available; if the source is unavailable, say the concrete blocker instead of guessing"},
			content:  "The weather in Springfield right now is clear, 23°C.",
		},
		{
			name:     "method_not_from_memory",
			subgoals: []string{"tell me the observed page title", "use tools now rather than answering from memory"},
			content:  `The observed page title is "Example Domain".`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := VerificationContext{UserPrompt: strings.Join(tc.subgoals, ". "), Subgoals: tc.subgoals}
			result := VerifyResponse(tc.content, ctx)
			if result.HasIssue("subgoal_coverage") {
				t.Fatalf("a non-content directive must not fire subgoal_coverage on a complete answer, got %+v", result.Issues)
			}
		})
	}
}

// TestVerifyResponse_StillFailsRealUncoverageAlongsideDirective guards the fix from
// over-reaching: excluding a non-content directive must NOT suppress a genuine content
// coverage failure. Two real content parts + a brevity directive, one content part
// uncovered → subgoal_coverage must still fire.
func TestVerifyResponse_StillFailsRealUncoverageAlongsideDirective(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt: "Explain the root cause and propose a remediation plan. Keep it brief.",
		Subgoals:   []string{"Explain the root cause", "propose a remediation plan", "keep it brief"},
	}
	result := VerifyResponse("The root cause was a stale cache entry in the billing service.", ctx)
	if !result.HasIssue("subgoal_coverage") {
		t.Fatalf("a genuinely uncovered content part must still fire subgoal_coverage, got %+v", result.Issues)
	}
}

func TestVerifyResponse_FailsWhenActionPlanMissing(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:         "Explain the root cause and propose a remediation plan",
		RequiresActionPlan: true,
		Subgoals:           []string{"Explain the root cause", "propose a remediation plan"},
	}

	result := VerifyResponse("The root cause was a stale cache entry in billing.", ctx)
	if result.Passed {
		t.Fatal("expected verification failure when action plan is missing")
	}
}

func TestVerificationSubgoals_DoesNotDoubleCountWholePromptAndConjunctionParts(t *testing.T) {
	goals := verificationSubgoals("Explain the root cause and propose a remediation plan")
	if len(goals) != 2 {
		t.Fatalf("expected 2 canonical subgoals, got %+v", goals)
	}
	if goals[0] != "Explain the root cause" || goals[1] != "propose a remediation plan" {
		t.Fatalf("unexpected canonical subgoals: %+v", goals)
	}
}

func TestVerificationSubgoals_StripsOutputShapeDirective(t *testing.T) {
	goals := verificationSubgoals("Count markdown files recursively in the target docs dir and return only the number.")
	if len(goals) != 1 {
		t.Fatalf("expected 1 semantic subgoal, got %+v", goals)
	}
	if goals[0] != "Count markdown files recursively in the target docs dir" {
		t.Fatalf("unexpected semantic subgoal: %+v", goals)
	}
}

func TestNormalizeSemanticSubgoals_DropsFormattingOnlyGoals(t *testing.T) {
	goals := normalizeSemanticSubgoals([]string{
		"Reply with only the number 1.",
		"Count markdown files recursively in the target docs dir and return only the number.",
	})
	if len(goals) != 1 {
		t.Fatalf("expected 1 semantic subgoal, got %+v", goals)
	}
	if goals[0] != "Count markdown files recursively in the target docs dir" {
		t.Fatalf("unexpected semantic subgoal: %+v", goals)
	}
}

func TestBuildVerificationContext_UsesSessionHistoryAsContinuityEvidence(t *testing.T) {
	sess := session.New("s-history", "a1", "Bot")
	sess.AddUserMessage("Remember this exact project codename for later: basalt-orchid. Also remember these output rules for later replies: answer in lowercase, use semicolons, and mention the codename. Reply only with noted.")
	sess.AddAssistantMessage("noted.", nil)
	sess.AddUserMessage("What codename and output rules did I tell you to remember? Reply on one line.")

	ctx := BuildVerificationContext(sess, nil)
	if !ctx.HasCanonicalEvidence {
		t.Fatal("expected continuity question to promote session history to canonical evidence")
	}
	if len(ctx.EvidenceItems) == 0 {
		t.Fatal("expected continuity evidence items")
	}
}

func TestBuildVerificationContext_UsesSessionHistoryForEarlierThisSessionPrompt(t *testing.T) {
	sess := session.New("s-current-topic", "a1", "Bot")
	sess.AddUserMessage("I am thinking about riding my motorcycle from Geneva to Chamonix today.")
	sess.AddAssistantMessage("I can help check weather and route concerns for that ride.", nil)
	sess.AddUserMessage("What trip were we discussing earlier in this session? Keep it to one sentence.")

	ctx := BuildVerificationContext(sess, nil)
	if !ctx.HasCanonicalEvidence {
		t.Fatal("expected current-session recall to promote recent session history to canonical evidence")
	}
	if len(ctx.EvidenceItems) == 0 {
		t.Fatal("expected current-session history evidence items")
	}
}

func TestBuildVerificationContext_StripsFormattingOnlySessionSubgoals(t *testing.T) {
	sess := session.New("s-format", "a1", "Bot")
	sess.AddUserMessage("Reply with only the number 1.")
	sess.SetTaskVerificationHints("task", "simple", "execute_directly", []string{"Reply with only the number 1."})

	ctx := BuildVerificationContext(sess, nil)
	if len(ctx.Subgoals) != 0 {
		t.Fatalf("subgoals = %+v, want none after formatting normalization", ctx.Subgoals)
	}
}

func TestBuildVerificationContext_ContinuityEvidenceOverridesGenericGaps(t *testing.T) {
	sess := session.New("s-history-gap", "a1", "Bot")
	sess.AddUserMessage("Remember this exact project codename for later: basalt-orchid. Reply only with noted.")
	sess.AddAssistantMessage("noted.", nil)
	sess.AddUserMessage("What codename did I tell you to remember? Reply on one line.")
	sess.SetMemoryContext("[Active Memory]\n\n[Retrieved Evidence]\n1. [semantic, 0.8] unrelated fact\n[Gaps]\n- No relevant procedures\n")

	ctx := BuildVerificationContext(sess, nil)
	if !ctx.HasCanonicalEvidence {
		t.Fatal("expected canonical continuity evidence")
	}
	if ctx.HasGaps {
		t.Fatal("continuity evidence should override generic retrieval gaps")
	}
}

func TestVerifyResponse_PassesWhenActionPlanGoalUsesEquivalentRemediationLanguage(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:         "Explain the root cause and propose a remediation plan",
		RequiresActionPlan: true,
		Subgoals:           []string{"Explain the root cause", "propose a remediation plan"},
	}

	result := VerifyResponse("The root cause was a stale cache entry in billing. Recommended fix: invalidate the cache on deploy and add a consistency check before invoice generation.", ctx)
	if !result.Passed {
		t.Fatalf("expected equivalent remediation language to satisfy plan coverage, got %+v", result.Issues)
	}
}

func TestVerifyResponse_PassesWhenAffectedSystemsAnswerIsCautiousAndPartiallySupported(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt: "Create a report that explains the root cause and identifies which systems were affected.",
		Subgoals: []string{
			"Create a report that explains the root cause",
			"identifies which systems were affected.",
		},
		EvidenceItems: []string{
			"Billing service cache invalidation failed after deploy",
		},
		HasGaps:       true,
		MemoryGapKind: session.MemoryGapNoEvidence,
	}

	result := VerifyResponse("The root cause was a stale billing cache. The available evidence confirms impact to billing, but ledger still needs verification.", ctx)
	if !result.Passed {
		t.Fatalf("expected cautious partial-entity answer to pass, got %+v", result.Issues)
	}
}

func TestVerifyResponse_PassesWhenOnlyMissingMemoryTiersRemain(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:    "In Go, what does len(slice) return when the slice is nil?",
		Intent:        "code",
		PlannedAction: "execute_directly",
		HasEvidence:   true,
		HasGaps:       true,
		MemoryGapKind: session.MemoryGapMissingTiers,
	}

	result := VerifyResponse("len on a nil slice returns 0 in Go.", ctx)
	if !result.Passed {
		t.Fatalf("expected missing-tier gaps to stay neutral, got %+v", result.Issues)
	}
}

func TestVerifyResponse_PassesDerivableQuestionWithoutMemoryEvidence(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:    "What is 2 + 2?",
		Intent:        "question",
		PlannedAction: "execute_directly",
		HasGaps:       true,
		MemoryGapKind: session.MemoryGapNoEvidence,
	}

	result := VerifyResponse("4", ctx)
	if !result.Passed {
		t.Fatalf("expected derivable no-evidence question to remain neutral, got %+v", result.Issues)
	}
}

func TestVerifyResponse_PassesDerivableQuestionWithIrrelevantEvidencePresent(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:    "What is 2 + 2?",
		Intent:        "question",
		PlannedAction: "execute_directly",
		Subgoals:      []string{"what is 2 + 2"},
		EvidenceItems: []string{
			"Working memory count: 1",
			"Episodic memory count: 4178",
		},
	}

	result := VerifyResponse("4", ctx)
	if !result.Passed {
		t.Fatalf("expected derivable direct-fact answer to stay evidence-neutral, got %+v", result.Issues)
	}
}

func TestVerifyResponse_PassesDerivableLanguageFactWithIrrelevantEvidencePresent(t *testing.T) {
	ctx := VerificationContext{
		UserPrompt:    "In Go, what does `len(slice)` return when the slice is nil?",
		PlannedAction: "execute_directly",
		Subgoals:      []string{"in go, what does len(slice) return when the slice is nil"},
		EvidenceItems: []string{
			"Working memory count: 1",
			"Semantic memory count: 2266",
		},
	}

	result := VerifyResponse("`len` returns 0 for a nil slice.", ctx)
	if !result.Passed {
		t.Fatalf("expected derivable language/runtime fact to stay evidence-neutral, got %+v", result.Issues)
	}
}
