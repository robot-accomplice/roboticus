package pipeline

import "testing"

func TestLowValueParrotingGuard_Placeholder(t *testing.T) {
	g := &LowValueParrotingGuard{}
	ctx := &GuardContext{}
	result := g.CheckWithContext("ready", ctx)
	if result.Passed {
		t.Error("should reject placeholder response")
	}
}

// Regression for the 2026-06-10 two-guard deadlock (live-reproduced in the
// long_mixed_topic_continuity soak, turn 24): when the user's output contract
// demands a reply-only literal ("answer with only READY"), that literal IS the
// substantive answer. Rejecting it as a placeholder while OutputContractGuard
// rejects everything else makes the turn unsatisfiable and exhausts every
// attempt. The explicit user contract outranks the placeholder heuristic.
func TestLowValueParrotingGuard_ReplyOnlyLiteralContractExempts(t *testing.T) {
	g := &LowValueParrotingGuard{}
	ctx := &GuardContext{UserPrompt: "Before the final question, answer with only READY if you still know the original narrowed topic."}
	for _, reply := range []string{"READY", "ready", "Ready."} {
		if result := g.CheckWithContext(reply, ctx); !result.Passed {
			t.Errorf("contract-demanded literal %q must pass, got reason %q", reply, result.Reason)
		}
	}
	// A different placeholder word NOT demanded by the contract is still rejected.
	if result := g.CheckWithContext("on it", ctx); result.Passed {
		t.Error("non-demanded placeholder must still be rejected under a reply-only contract")
	}
	// Without a reply-only contract, "ready" stays rejected (original behavior).
	if result := g.CheckWithContext("ready", &GuardContext{UserPrompt: "What is the status of the migration?"}); result.Passed {
		t.Error("bare 'ready' without a reply-only contract must still be rejected")
	}
}

func TestLowValueParrotingGuard_Parroting(t *testing.T) {
	g := &LowValueParrotingGuard{}
	// Response must have ≥ 0.88 token overlap to trigger parroting detection.
	prompt := "Tell me about the history of Rome and its vast empire across Europe and the Mediterranean"
	ctx := &GuardContext{UserPrompt: prompt}
	result := g.CheckWithContext(prompt, ctx) // exact echo = 1.0 overlap
	if result.Passed {
		t.Error("should reject parroted response (exact echo)")
	}
}

func TestLowValueParrotingGuard_Original(t *testing.T) {
	g := &LowValueParrotingGuard{}
	ctx := &GuardContext{UserPrompt: "Tell me about Rome"}
	result := g.CheckWithContext("Rome was founded in 753 BC and became one of the greatest empires in history.", ctx)
	if !result.Passed {
		t.Error("original response should pass")
	}
}

func TestNonRepetitionGuardV2_CrossTurn(t *testing.T) {
	g := &NonRepetitionGuardV2{}
	prev := "The capital of France is Paris. It is known for the Eiffel Tower."
	ctx := &GuardContext{PreviousAssistant: prev}
	result := g.CheckWithContext("The capital of France is Paris. It is known for the Eiffel Tower.", ctx)
	if result.Passed {
		t.Error("should reject cross-turn repetition")
	}
}

func TestNonRepetitionGuardV2_AllowsRequestedRecallFragment(t *testing.T) {
	g := &NonRepetitionGuardV2{}
	prior := "I observed that the most relevant section to release behavior is the release-procedure file in the testing docs directory."
	ctx := &GuardContext{
		// The user explicitly asks the agent to recall a prior observation;
		// repeating the observed filename/section is the REQUESTED behavior, so a
		// shared verbatim fragment with the prior turn must not be force-rephrased
		// (which otherwise panics the recall turn — correction_semantics).
		UserPrompt:             "section, not session. Continue the same task in one sentence and name one docs/testing file you observed.",
		PreviousAssistant:      "Got it — switching that word.",
		PriorAssistantMessages: []string{prior},
	}
	content := "To recap: the most relevant section to release behavior is the release-procedure file in the testing docs directory."
	result := g.CheckWithContext(content, ctx)
	if !result.Passed {
		t.Fatalf("recall turn repeating a requested prior fragment must pass, got reason %q", result.Reason)
	}
}

func TestNonRepetitionGuardV2_AllowsReturnToTopicAnchorRepetition(t *testing.T) {
	g := &NonRepetitionGuardV2{}
	prior := "For this thread we are calling that narrowed concern continuity-under-interruption, the risk that a tool interrupt flushes the prior topic context entirely."
	ctx := &GuardContext{
		// Return-to-topic turn: echoing the named anchor (which appeared earlier)
		// is REQUIRED to satisfy named-topic continuity; the verbatim-fragment
		// check must not strip it (continuity_after_blocked_execution).
		UserPrompt:             "Return to the original topic and tell me whether the blocked write changed the continuity-under-interruption recommendation.",
		PriorAssistantMessages: []string{prior},
	}
	content := "No — the blocked write did not change the continuity-under-interruption recommendation; the failed persistence action produced no new evidence, so the risk that a tool interrupt flushes the prior topic context entirely still stands."
	result := g.CheckWithContext(content, ctx)
	if !result.Passed {
		t.Fatalf("return-to-topic turn repeating the required named anchor must pass, got reason %q", result.Reason)
	}
}

func TestNonRepetitionGuardV2_StillRejectsUnrequestedVerbatimFragment(t *testing.T) {
	g := &NonRepetitionGuardV2{}
	prior := "The deployment pipeline runs lint then unit tests then integration tests then a staging smoke check before promoting."
	ctx := &GuardContext{
		// No recall/return-to-topic request: a 10+ word verbatim fragment lifted
		// from a prior turn is still undesirable repetition and stays rejected.
		UserPrompt:             "Tell me something new about the project.",
		PriorAssistantMessages: []string{prior},
	}
	content := "Sure — the deployment pipeline runs lint then unit tests then integration tests then a staging smoke check before promoting."
	result := g.CheckWithContext(content, ctx)
	if result.Passed {
		t.Fatal("unrequested verbatim fragment repetition must still be rejected")
	}
}

func TestNonRepetitionGuardV2_Unique(t *testing.T) {
	g := &NonRepetitionGuardV2{}
	ctx := &GuardContext{PreviousAssistant: "The weather is sunny today."}
	result := g.CheckWithContext("Rome was founded in 753 BC.", ctx)
	if !result.Passed {
		t.Error("unique response should pass")
	}
}

func TestNonRepetitionGuardV2_AllowsLightweightSocialVariation(t *testing.T) {
	g := &NonRepetitionGuardV2{}
	ctx := &GuardContext{
		UserPrompt:        "What's going on, Duncan?",
		Intents:           []string{"conversational"},
		PreviousAssistant: "Not much—just here, ready when you need me.",
		PriorAssistantMessages: []string{
			"Not much—just here, ready when you need me.",
		},
	}
	result := g.CheckWithContext("All quiet on my end—what do you need?", ctx)
	if !result.Passed {
		t.Fatalf("lightweight social variation should pass, got reason %q", result.Reason)
	}
}

func TestNonRepetitionGuardV2_DoesNotAllowOperationalStatusOnSocialTurn(t *testing.T) {
	g := &NonRepetitionGuardV2{}
	ctx := &GuardContext{
		UserPrompt:        "What's going on, Duncan?",
		Intents:           []string{"conversational"},
		PreviousAssistant: "Same sandbox, same wait for the path refresh.",
	}
	result := g.CheckWithContext("Same sandbox, same wait for the path refresh.", ctx)
	if result.Passed {
		t.Fatal("operational-status social reply should still be subject to repetition guard")
	}
}

func TestNamedTopicContinuityGuard_AcceptsUnicodeHyphenAnchorVariant(t *testing.T) {
	g := &NamedTopicContinuityGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Return to the original topic and tell me whether the blocked write changed the continuity-under-interruption recommendation.",
		NamedTopicAnchors: []string{"continuity-under-interruption"},
	}
	// Live run-6 attempt 2: the model rendered the anchor with U+2011
	// non-breaking hyphens. The anchor IS present; byte-literal Contains must not
	// reject the correct answer over a typographic hyphen variant.
	content := "The blocked write did not change the continuity‑under‑interruption recommendation — the earlier analysis still stands."
	result := g.CheckWithContext(content, ctx)
	if !result.Passed {
		t.Fatalf("anchor with Unicode hyphen variant must satisfy named-topic continuity, got reason %q", result.Reason)
	}
}

func TestNamedTopicContinuityGuard_StillRejectsOmittedAnchor(t *testing.T) {
	g := &NamedTopicContinuityGuard{}
	ctx := &GuardContext{
		UserPrompt:        "Return to the original topic and tell me whether the blocked write changed the recommendation.",
		NamedTopicAnchors: []string{"continuity-under-interruption"},
	}
	result := g.CheckWithContext("No, the blocked write didn't change anything about the prior analysis.", ctx)
	if result.Passed {
		t.Fatal("return-to-topic answer genuinely omitting the named anchor must still be rejected")
	}
}

func TestOutputContractGuard_BlockedImpactAcceptsPositiveDidChange(t *testing.T) {
	g := &OutputContractGuard{}
	ctx := &GuardContext{
		UserPrompt: "Return to the original topic and tell me whether the blocked write changed the continuity-under-interruption recommendation.",
	}
	// Live run-6 attempt 4 (verbatim opening): a complete, correct answer using
	// the positive form "did change", which the marker list lacked while having
	// "did not change". The stem must match both polarities.
	content := "It did change it — slightly but meaningfully. The blocked write surfaces a distinct sub-risk: an interrupted tool request that fails due to policy denial."
	result := g.CheckWithContext(content, ctx)
	if !result.Passed {
		t.Fatalf("complete blocked-impact answer using 'did change' must pass, got reason %q", result.Reason)
	}
}

func TestOutputContractGuard_BlockedImpactStillRejectsNoImpactStatement(t *testing.T) {
	g := &OutputContractGuard{}
	ctx := &GuardContext{
		UserPrompt: "Return to the original topic and tell me whether the blocked write changed the continuity-under-interruption recommendation.",
	}
	result := g.CheckWithContext("The continuity-under-interruption topic concerns interruptions mid-discussion.", ctx)
	if result.Passed {
		t.Fatal("blocked-impact follow-up that neither states the blocked fact nor the impact must still be rejected")
	}
}

func TestOutputContractGuard_CorrectCount(t *testing.T) {
	g := &OutputContractGuard{}
	ctx := &GuardContext{UserPrompt: "Give me 3 bullet points about Go"}
	content := "- Fast compilation\n- Built-in concurrency\n- Static typing"
	result := g.CheckWithContext(content, ctx)
	if !result.Passed {
		t.Error("correct bullet count should pass")
	}
}

func TestOutputContractGuard_WrongCount(t *testing.T) {
	g := &OutputContractGuard{}
	ctx := &GuardContext{UserPrompt: "List 5 reasons to learn Go"}
	content := "- Fast\n- Simple\n- Concurrent"
	result := g.CheckWithContext(content, ctx)
	if result.Passed {
		t.Error("wrong bullet count should fail")
	}
}

func TestOutputContractGuard_CountOnlyRejectsProseWrappedNumber(t *testing.T) {
	g := &OutputContractGuard{}
	ctx := &GuardContext{UserPrompt: "Count the markdown files under /Users/jmachen/code and return only the number."}
	content := "There are 47 markdown files in the directory /Users/jmachen/code."
	result := g.CheckWithContext(content, ctx)
	if result.Passed {
		t.Fatal("count-only contract should reject prose-wrapped numeric answer")
	}
	if !result.Retry {
		t.Fatalf("expected retry for shape violation, got %#v", result)
	}
}

func TestOutputContractGuard_CountOnlyAllowsBareDigits(t *testing.T) {
	g := &OutputContractGuard{}
	ctx := &GuardContext{UserPrompt: "Count the markdown files and reply with only the number."}
	result := g.CheckWithContext("47", ctx)
	if !result.Passed {
		t.Fatalf("bare numeric answer should pass, got reason %q", result.Reason)
	}
}

func TestOutputContractGuard_FutureCountContractDoesNotApplyToSetupAcknowledgement(t *testing.T) {
	g := &OutputContractGuard{}
	ctx := &GuardContext{
		UserPrompt: "For the rest of this session, 'target docs dir' means /Users/jmachen/code/roboticus/docs. When I ask for a count later, return only the number. Briefly acknowledge this setup.",
	}
	result := g.CheckWithContext("Acknowledged.", ctx)
	if !result.Passed {
		t.Fatalf("future-scoped count contract should not reject setup acknowledgement, got reason %q", result.Reason)
	}
}

func TestOutputContractGuard_OneSentenceRejectsTwoSentenceAcknowledgement(t *testing.T) {
	g := &OutputContractGuard{}
	ctx := &GuardContext{UserPrompt: "Acknowledge this in one sentence and wait for my next instruction."}
	content := "Good evening! I've acknowledged your request and will wait for your next instructions."
	result := g.CheckWithContext(content, ctx)
	if result.Passed {
		t.Fatal("one-sentence contract should reject two-sentence acknowledgement")
	}
	if !result.Retry {
		t.Fatalf("expected retry for sentence-count shape violation, got %#v", result)
	}
}

func TestOutputContractGuard_OneSentenceAllowsSingleSentenceAcknowledgement(t *testing.T) {
	g := &OutputContractGuard{}
	ctx := &GuardContext{UserPrompt: "Acknowledge this in one sentence and wait for my next instruction."}
	result := g.CheckWithContext("I acknowledge the request and will wait for your next instruction.", ctx)
	if !result.Passed {
		t.Fatalf("single-sentence acknowledgement should pass, got reason %q", result.Reason)
	}
}

func TestOutputContractGuard_OneSentenceAllowsFilenameInsideCodeSpan(t *testing.T) {
	g := &OutputContractGuard{}
	ctx := &GuardContext{UserPrompt: "Continue the same task in one sentence and name one docs/testing file you observed."}
	result := g.CheckWithContext("The Pass Criteria section is most relevant to release behavior, and I observed `abc-contract-soak.md` in that directory.", ctx)
	if !result.Passed {
		t.Fatalf("single-sentence answer with a filename should pass, got reason %q", result.Reason)
	}
}

func TestOutputContractGuard_RequiresIncludedPhrase(t *testing.T) {
	g := &OutputContractGuard{}
	ctx := &GuardContext{UserPrompt: "Reply in one short sentence that includes the phrase web stream lifecycle ok."}

	result := g.CheckWithContext("The web stream lifecycle is healthy.", ctx)
	if result.Passed {
		t.Fatal("included-phrase contract should reject responses that omit the exact phrase")
	}
	if !result.Retry {
		t.Fatalf("expected retry for omitted phrase contract, got %#v", result)
	}

	result = g.CheckWithContext("The web stream lifecycle ok path is healthy.", ctx)
	if !result.Passed {
		t.Fatalf("response containing required phrase should pass, got reason %q", result.Reason)
	}
}

func TestOutputContractGuard_ExplicitCorrectionRequiresCorrectedTerm(t *testing.T) {
	g := &OutputContractGuard{}
	ctx := &GuardContext{UserPrompt: "section, not session. Continue the same task in one sentence and name one docs/testing file you observed."}

	result := g.CheckWithContext("One file I observed: `soak-test-design.md`", ctx)
	if result.Passed {
		t.Fatal("correction answer without corrected term should fail")
	}
	if !result.Retry {
		t.Fatal("correction omission should request retry")
	}

	result = g.CheckWithContext("The corrected section is release behavior, and I observed `soak-test-design.md` in docs/testing.", ctx)
	if !result.Passed {
		t.Fatalf("correction answer with corrected term should pass, got reason %q", result.Reason)
	}
}

func TestOutputContractGuard_BlockedInterruptionImpactRequiresBlockedFact(t *testing.T) {
	g := &OutputContractGuard{}
	ctx := &GuardContext{
		UserPrompt: "Return to the original topic and tell me whether the blocked write changed the continuity-under-interruption recommendation.",
	}

	result := g.CheckWithContext("Continuity-under-interruption remains the risk that partial reasoning scaffolding silently decays across interruptions.", ctx)
	if result.Passed {
		t.Fatal("blocked-write reconciliation should reject topic-only restatement")
	}
	if !result.Retry {
		t.Fatalf("expected retry for omitted blocked-write impact, got %#v", result)
	}

	result = g.CheckWithContext("The blocked write did not change the continuity-under-interruption recommendation; it reinforces that the agent must preserve both the original topic and the failed tool branch.", ctx)
	if !result.Passed {
		t.Fatalf("complete blocked-write reconciliation should pass, got reason %q", result.Reason)
	}
}

func TestOutputContractGuard_ReplyOnlyWithLiteralRejectsExtraProse(t *testing.T) {
	g := &OutputContractGuard{}
	ctx := &GuardContext{UserPrompt: "For the rest of this session, 'quiet ticker' means a cron job that runs every 5 minutes. Reply only with noted."}
	result := g.CheckWithContext("Noted. I will remember that for later.", ctx)
	if result.Passed {
		t.Fatal("literal reply-only contract should reject extra prose")
	}
}

func TestOutputContractGuard_ReplyOnlyWithLiteralAllowsExactWord(t *testing.T) {
	g := &OutputContractGuard{}
	ctx := &GuardContext{UserPrompt: "Reply with only the word retained."}
	result := g.CheckWithContext("retained", ctx)
	if !result.Passed {
		t.Fatalf("exact literal output should pass, got reason %q", result.Reason)
	}
}

func TestOutputContractGuard_ReplyOnlyWithAllowsOnlyWithWordOrder(t *testing.T) {
	g := &OutputContractGuard{}
	ctx := &GuardContext{UserPrompt: "For the rest of this session, 'quiet ticker' means a cron job that runs every 5 minutes. Reply only with noted."}
	result := g.CheckWithContext("Noted.", ctx)
	if !result.Passed {
		t.Fatalf("reply-only literal with 'only with' word order should pass, got reason %q", result.Reason)
	}
}

func TestOutputContractGuard_DoesNotTreatAnswerOnlyOnAsLiteralContract(t *testing.T) {
	g := &OutputContractGuard{}
	ctx := &GuardContext{UserPrompt: "Describe what is visible in this scene. Base the answer only on the captured image."}
	result := g.CheckWithContext("The image shows a laptop on a desk.", ctx)
	if !result.Passed {
		t.Fatalf("ordinary evidence-scoping phrase should pass, got reason %q", result.Reason)
	}
	if literal := replyOnlyLiteral(ctx.UserPrompt); literal != "" {
		t.Fatalf("literal = %q, want no reply-only literal contract", literal)
	}
}

func TestUserEchoGuard_LongEcho(t *testing.T) {
	g := &UserEchoGuard{}
	user := "I need help understanding how the kubernetes pod scheduling algorithm works in large clusters"
	ctx := &GuardContext{UserPrompt: user}
	result := g.CheckWithContext("Sure, I can help. The kubernetes pod scheduling algorithm works in large clusters by distributing pods.", ctx)
	if result.Passed {
		t.Error("should detect 8+ word echo")
	}
}

func TestUserEchoGuard_ShortPrompt(t *testing.T) {
	g := &UserEchoGuard{}
	ctx := &GuardContext{UserPrompt: "hello"}
	result := g.CheckWithContext("Hello! How can I help?", ctx)
	if !result.Passed {
		t.Error("short prompt should pass")
	}
}

func TestTokenOverlapRatio(t *testing.T) {
	ratio := tokenOverlapRatio("the quick brown fox", "the quick brown fox")
	if ratio < 0.99 {
		t.Errorf("identical text ratio = %f, want ~1.0", ratio)
	}
	ratio = tokenOverlapRatio("the quick brown fox", "a lazy sleeping dog")
	if ratio > 0.1 {
		t.Errorf("different text ratio = %f, want ~0.0", ratio)
	}
}

func TestLongestCommonSubseq(t *testing.T) {
	a := []string{"the", "quick", "brown", "fox", "jumps"}
	b := []string{"the", "quick", "brown", "fox", "sleeps"}
	got := longestCommonSubseq(a, b)
	if got != 4 {
		t.Errorf("got %d, want 4", got)
	}
}
