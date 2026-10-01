package pipeline

import "testing"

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
	ctx := &GuardContext{UserPrompt: "Count the markdown files under /Users/operator/code and return only the number."}
	content := "There are 47 markdown files in the directory /Users/operator/code."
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
		UserPrompt: "For the rest of this session, 'target docs dir' means /Users/operator/code/kopos/docs. When I ask for a count later, return only the number. Briefly acknowledge this setup.",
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

// The phrase must appear as whole words. A substring match let "Web stream lifecycle okay." satisfy
// "web stream lifecycle ok": on 2026-09-23 that was the only 3B "pass" of web_chat_stream_liveness,
// and it hid a framework defect for a week (v1.7.0 RCA, sections 2 and 8). The same answer recurred
// in the 2026-10-01 real-path proof.
func TestOutputContractGuard_IncludedPhraseMatchesWholeWords(t *testing.T) {
	g := &OutputContractGuard{}
	cases := []struct {
		prompt, answer string
		pass           bool
	}{
		{"Reply in one short sentence that includes the phrase web stream lifecycle ok.", "Web stream lifecycle okay.", false},
		{"Reply in one short sentence that includes the phrase web stream lifecycle ok.", "web stream lifecycle ok.", true},
		{"Reply in one short sentence that includes the phrase web stream lifecycle ok.", "Web stream lifecycle OK!", true},
		{"Reply in one short sentence that includes the phrase web stream lifecycle ok.", "web stream lifecycle ok, ready to help", true},
		{"Reply in one short sentence that includes the phrase web stream lifecycle ok.", "web stream lifecycle ok", true},
		{"Reply in one short sentence that includes the phrase web stream lifecycle ok.", "subweb stream lifecycle ok.", false},
		{"Reply in one sentence that includes the phrase release v1.7.0.", "The release v1.7.0 is out.", true},
		{"Reply in one sentence that includes the phrase release v1.7.0.", "The release v1.7.01 is out.", false},
		{"Reply in one sentence that includes the phrase I like C++.", "Honestly, I like C++ a lot.", true},
		{"Reply in one sentence that includes the phrase café ok.", "Le café okay.", false},
		{"Reply in one sentence that includes the phrase café ok.", "Le café ok.", true},
	}
	for _, c := range cases {
		got := g.CheckWithContext(c.answer, &GuardContext{UserPrompt: c.prompt}).Passed
		if got != c.pass {
			t.Errorf("prompt %q, answer %q: passed=%v, want %v", c.prompt, c.answer, got, c.pass)
		}
	}
}

// Every contract the prompt sets must be checked. The guard returned Passed as soon as the phrase
// contract was met, so a second contract in the same prompt was never evaluated: on 2026-09-23 a
// two-sentence answer passed "Reply in one short sentence that includes the phrase ..." (v1.7.0 RCA).
func TestOutputContractGuard_ChecksEveryContract(t *testing.T) {
	g := &OutputContractGuard{}
	phraseAndSentence := &GuardContext{UserPrompt: "Reply in one short sentence that includes the phrase web stream lifecycle ok."}

	r := g.CheckWithContext("Web streams had an issue, but they are back. Web stream lifecycle ok.", phraseAndSentence)
	if r.Passed || !r.Retry || r.Reason != "response violated one-sentence output contract" {
		t.Fatalf("a two-sentence answer that contains the phrase must fail the one-sentence contract; got %#v", r)
	}

	bullets := &GuardContext{UserPrompt: "Give me 3 bullet points that include the phrase release ready."}
	r = g.CheckWithContext("- release ready for review\n- tests are green", bullets)
	if r.Passed || r.Reason != "requested 3 items but response has 2" {
		t.Fatalf("an answer with the phrase but the wrong bullet count must fail the bullet contract; got %#v", r)
	}

	if r = g.CheckWithContext("The web stream lifecycle ok signal is green.", phraseAndSentence); !r.Passed {
		t.Fatalf("an answer meeting every contract must pass; got %#v", r)
	}
}

// When several contracts fail, the first in the established order is reported, with its established
// text. post_success_retry_policy_decision.go matches the one-sentence reason exactly, so the reason
// strings and their precedence are part of the contract, not decoration.
func TestOutputContractGuard_ReportsFirstViolationInOrder(t *testing.T) {
	g := &OutputContractGuard{}
	ctx := &GuardContext{UserPrompt: "Reply in one short sentence that includes the phrase web stream lifecycle ok."}
	r := g.CheckWithContext("Everything is fine. The lifecycle works.", ctx)
	if r.Reason != "response omitted required phrase: web stream lifecycle ok" {
		t.Fatalf("with both the phrase and the sentence count wrong, the phrase reason comes first; got %q", r.Reason)
	}
}

// "one short sentence" is a one-sentence contract. The pattern matched only "one sentence" and
// "single sentence", so the scenario prompt "Reply in one short sentence that includes the phrase
// ..." set no sentence contract at all.
func TestOneSentenceContract_DetectsALengthWord(t *testing.T) {
	for _, p := range []string{
		"Reply in one sentence.", "Answer in a single sentence.",
		"Reply in one short sentence.", "Give one brief sentence.", "Use a single concise sentence.",
	} {
		if !oneSentenceContractRe.MatchString(p) {
			t.Errorf("%q must set a one-sentence contract", p)
		}
	}
	for _, p := range []string{"Write one paragraph.", "Summarize in a few sentences.", "Reply in one short paragraph."} {
		if oneSentenceContractRe.MatchString(p) {
			t.Errorf("%q must not set a one-sentence contract", p)
		}
	}
}
