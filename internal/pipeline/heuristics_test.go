package pipeline

import (
	"roboticus/internal/pipeline/classify"
	"strings"
	"testing"
)

func ContextualizeShortFollowup(session *Session, content string) (string, bool) {
	return contextualizeShortFollowup(session, content, nil)
}

func contextualizeShortFollowup(session *Session, content string, topicDiverges func(content, pendingSubject string) bool) (string, bool) {
	e := expandShortFollowup(session, content, topicDiverges)
	return e.content, e.correction
}

func TestIsShortFollowupForPreviousReply(t *testing.T) {
	tests := []struct {
		input string
		want  bool
	}{
		{"what's that from?", true},
		{"Source?", true},
		{"Tell me about quantum computing", false},
		{strings.Repeat("a", 100), false},
	}
	for _, tt := range tests {
		if got := isShortFollowupForPreviousReply(tt.input); got != tt.want {
			t.Errorf("isShortFollowupForPreviousReply(%q) = %v, want %v", tt.input, got, tt.want)
		}
	}
}

func TestIsShortReactiveSarcasm(t *testing.T) {
	tests := []struct {
		input string
		want  bool
	}{
		{"sure", true},
		{"wow", true},
		{"right.", true},
		{"right...", true},
		{"lol sure", false}, // not exact match
		{"Can you explain the delegation architecture?", false},
		{strings.Repeat("a", 40), false}, // too long
	}
	for _, tt := range tests {
		if got := isShortReactiveSarcasm(tt.input); got != tt.want {
			t.Errorf("isShortReactiveSarcasm(%q) = %v, want %v", tt.input, got, tt.want)
		}
	}
}

func TestIsShortContradictionFollowup(t *testing.T) {
	tests := []struct {
		input string
		want  bool
	}{
		{"no that's wrong", true},
		{"that's incorrect", true},
		{"incorrect", true},
		{"Tell me more about that", false},
	}
	for _, tt := range tests {
		if got := isShortContradictionFollowup(tt.input); got != tt.want {
			t.Errorf("isShortContradictionFollowup(%q) = %v, want %v", tt.input, got, tt.want)
		}
	}
}

func TestContextualizeShortFollowup_NormalPassthrough(t *testing.T) {
	sess := newTestSession("s1")
	expanded, correction := ContextualizeShortFollowup(sess, "Normal question")
	if expanded != "Normal question" {
		t.Errorf("expected passthrough, got %q", expanded)
	}
	if correction {
		t.Error("normal question should not be correction")
	}
}

func TestContextualizeShortFollowup_SarcasmExpands(t *testing.T) {
	// Sarcasm coaching fires only when the previous reply gives the user
	// something to be sarcastic ABOUT — a failure/apology/non-answer. The bare
	// word alone is not enough (see _SincereAfterGoodReplyNotSarcasm below).
	sess := newTestSession("s-sarcasm")
	sess.AddUserMessage("Fetch the overnight metrics.")
	sess.AddAssistantMessage("Sorry, I couldn't fetch the metrics — the request failed.", nil)
	expanded, correction := ContextualizeShortFollowup(sess, "great")
	if !strings.Contains(expanded, "sarcasm") {
		t.Errorf("expected sarcasm context, got %q", expanded)
	}
	if !strings.Contains(expanded, "couldn't fetch the metrics") {
		t.Errorf("expected previous reply excerpt, got %q", expanded)
	}
	if !correction {
		t.Error("sarcasm should be correction turn")
	}
}

// Regression for the 2026-06-10 live over-fire: a bare "great"/"sure" after a
// substantive, SUCCESSFUL reply is sincere praise, not sarcasm. Coaching the
// model to "acknowledge the miss and not treat it as praise" then makes it
// apologize for nothing. With no failure/apology marker in the prior reply the
// sarcasm scaffold must NOT fire and the turn is not a correction.
func TestContextualizeShortFollowup_SincereAfterGoodReplyNotSarcasm(t *testing.T) {
	sess := newTestSession("s-sincere")
	sess.AddUserMessage("Summarize the overnight alerts.")
	sess.AddAssistantMessage("Three alerts fired overnight: two disk-space warnings on db-01 and one resolved latency spike on the API gateway.", nil)
	expanded, correction := ContextualizeShortFollowup(sess, "great")
	if strings.Contains(expanded, "sarcasm") {
		t.Errorf("sincere praise after a successful reply must not trigger sarcasm coaching, got %q", expanded)
	}
	if correction {
		t.Error("sincere praise is not a correction turn")
	}
}

func TestContextualizeShortFollowup_ContradictionExpands(t *testing.T) {
	sess := newTestSession("s-contra")
	sess.AddUserMessage("What color is the sky?")
	sess.AddAssistantMessage("The sky is green.", nil)
	expanded, correction := ContextualizeShortFollowup(sess, "no that's wrong")
	if !strings.Contains(expanded, "disputed") {
		t.Errorf("expected dispute context, got %q", expanded)
	}
	if !strings.Contains(expanded, "sky is green") {
		t.Errorf("expected previous reply excerpt, got %q", expanded)
	}
	if !correction {
		t.Error("contradiction should be correction turn")
	}
}

func TestContextualizeShortFollowup_ReferentialExecutionTask(t *testing.T) {
	sess := newTestSession("s-reference")
	sess.AddUserMessage("Can you read my vault and give me an executive summary?")
	sess.AddAssistantMessage("The observed vault contains a `Duncan/` directory inside `/Users/operator/Desktop/My Vault`, which the operator identified as the shared-knowledge section.", nil)

	expanded, correction := ContextualizeShortFollowup(sess, "I want you to examine it")

	if correction {
		t.Fatal("referential execution follow-up should not be treated as correction")
	}
	for _, want := range []string{
		"referential execution request",
		"Duncan/",
		"/Users/operator/Desktop/My Vault",
		"child of an allowed path",
		"attempt the relevant tool",
	} {
		if !strings.Contains(expanded, want) {
			t.Fatalf("expanded follow-up missing %q: %q", want, expanded)
		}
	}
}

func TestContextualizeShortFollowup_PendingActionConfirmation(t *testing.T) {
	sess := newTestSession("s-pending-action")
	sess.AddUserMessage("Use the ghola tool to get the latest scores from Metacritic.")
	sess.AddAssistantMessage("I need to proceed by examining the retrieved HTML content and extracting the relevant game scores. Please confirm if you would like me to proceed with this method.", nil)

	expanded, correction := ContextualizeShortFollowup(sess, "Please do.")

	if correction {
		t.Fatal("pending action confirmation should not be treated as correction")
	}
	for _, want := range []string{
		"Current-turn continuation context",
		"Execution instruction: execute the resolved pending action now",
		"Original user task",
		"Use the ghola tool",
		"Resolved pending action",
		"retrieved HTML content",
		"extracting the relevant game scores",
	} {
		if !strings.Contains(expanded, want) {
			t.Fatalf("expanded confirmation missing %q: %q", want, expanded)
		}
	}
}

func TestContextualizeShortFollowup_ExecutesStructuredNextStepsWithoutMagicPhrase(t *testing.T) {
	sess := newTestSession("s-structured-next-steps")
	sess.AddUserMessage("Please review the code and architecture docs.")
	sess.AddAssistantMessage(`I found the architecture documentation.

Next Steps:
1. Review ARCHITECTURE.md and architecture_rules.md.
2. Compare those rules directly with the code.
3. Summarize alignment and gaps.`, nil)

	expanded, correction := ContextualizeShortFollowup(sess, "Great, execute the next steps identified in your last message.")

	if correction {
		t.Fatal("structured next-step continuation should not be treated as correction")
	}
	for _, want := range []string{
		"Current-turn continuation context",
		"Execution instruction: execute the resolved pending action now",
		"Original user task",
		"Review ARCHITECTURE.md",
		"Compare those rules directly with the code",
		"Operator follow-up: Great, execute the next steps identified in your last message.",
	} {
		if !strings.Contains(expanded, want) {
			t.Fatalf("expanded structured continuation missing %q: %q", want, expanded)
		}
	}
}

func TestIsShortStateContinuation_ExcludesGreetings(t *testing.T) {
	if isShortStateContinuation("Welcome back, Duncan") {
		t.Error("a social greeting must not be treated as a state-continuation signal")
	}
	if isShortStateContinuation("hi there") {
		t.Error("a greeting must not be a state-continuation signal")
	}
	// A greeting prefix that also carries a continuation directive must still continue.
	if !isShortStateContinuation("hey continue") {
		t.Error("a greeting prefix carrying a continuation directive must still register as continuation")
	}
	if !isShortStateContinuation("Fine.") {
		t.Error("an affirmative short continuation must still register")
	}
}

func TestContextualizeShortFollowup_GreetingOffersResumeWithoutExecuting(t *testing.T) {
	// Live Telegram regression: a bare "Welcome back, Duncan" auto-executed a
	// stale MeteoSwiss weather task. Persistence is good; silently resuming and
	// running tools is the defect. Greet + offer to resume, never auto-execute.
	sess := newTestSession("s-greeting-pending")
	sess.AddUserMessage("Get me the weather forecast for Springfield from MeteoSwiss.")
	sess.AddAssistantMessage("The next step is to navigate the MeteoSwiss page and click the Geneve / Cointrin station to read the forecast.", nil)

	expanded, correction := ContextualizeShortFollowup(sess, "Welcome back, Duncan")

	if correction {
		t.Fatal("a greeting should not be treated as a correction")
	}
	if strings.Contains(expanded, "execute the resolved pending action now") {
		t.Fatalf("a bare greeting must not force execution of a stale pending action: %q", expanded)
	}
	if !strings.Contains(strings.ToLower(expanded), "offer to resume") {
		t.Fatalf("a greeting with unfinished work should offer to resume it, not ignore it: %q", expanded)
	}
}

func TestContextualizeShortFollowup_StateBasedContinuationWithoutMagicPhrase(t *testing.T) {
	sess := newTestSession("s-state-continuation")
	sess.AddUserMessage("Get the Metacritic score for Vampire Crawlers.")
	sess.AddAssistantMessage("The next step is targeted parsing of score elements and structured data from the observed page.", nil)

	expanded, correction := ContextualizeShortFollowup(sess, "Fine.")

	if correction {
		t.Fatal("state-based continuation should not be treated as correction")
	}
	for _, want := range []string{
		"Current-turn continuation context",
		"targeted parsing",
		"observed page",
		"Operator follow-up: Fine.",
	} {
		if !strings.Contains(expanded, want) {
			t.Fatalf("expanded state continuation missing %q: %q", want, expanded)
		}
	}
}

func TestContextualizeShortFollowup_DatasetContinuationPreservesTravelPlanningObjective(t *testing.T) {
	sess := newTestSession("s-travel-dataset-continuation")
	sess.AddUserMessage("Perhaps you can help me plan for my trip by giving me a breakdown of weather and political conditions at either end of my journey and telling me how they might impact my flights and packing.")
	sess.AddAssistantMessage("Mind filling in the blanks?\n\n1. Departure city\n2. Exact travel date", nil)
	sess.AddUserMessage("I live in Geneva, Switzerland and will likely depart on Thursday or Friday of this week")
	sess.AddAssistantMessage("Got it — Geneva to Dubai, departing Thursday May 28 or Friday May 29.\n\nI can look up flights, weather, visa requirements, or anything else you need for the trip. Want me to start with flight options on those two days?", nil)

	expanded, correction := ContextualizeShortFollowup(sess, "give me the whole dataset")

	if correction {
		t.Fatal("dataset continuation should not be treated as correction")
	}
	for _, want := range []string{
		"Current-turn continuation context",
		"Geneva to Dubai",
		"flights, weather, visa requirements",
		"Operator follow-up: give me the whole dataset",
	} {
		if !strings.Contains(expanded, want) {
			t.Fatalf("expanded dataset continuation missing %q: %q", want, expanded)
		}
	}
}

func TestContextualizeShortFollowup_StateBasedContinuationTypoConfirmation(t *testing.T) {
	sess := newTestSession("s-state-continuation-typo")
	sess.AddUserMessage("Please review all subdirectories and compare architecture docs with code.")
	sess.AddAssistantMessage(`I located ARCHITECTURE.md and architecture_rules.md.

Next Steps:
1. Read ARCHITECTURE.md and architecture_rules.md.
2. Review the implementation under cmd/ and internal/.
3. Summarize alignment between the documentation and code.

If you'd like me to proceed with reviewing the architecture documentation in detail and comparing it to the implementation in the code, please confirm!`, nil)

	expanded, correction := ContextualizeShortFollowup(sess, "confirme")

	if correction {
		t.Fatal("typo/non-English low-information confirmation should not be treated as correction")
	}
	for _, want := range []string{
		"Current-turn continuation context",
		"Read ARCHITECTURE.md",
		"Review the implementation under cmd/ and internal/",
		"Operator follow-up: confirme",
	} {
		if !strings.Contains(expanded, want) {
			t.Fatalf("expanded state continuation missing %q: %q", want, expanded)
		}
	}
}

func TestContextualizeShortFollowup_StateBasedContinuationAllowsNegativeStop(t *testing.T) {
	sess := newTestSession("s-state-negative")
	sess.AddUserMessage("Get the Metacritic score for Vampire Crawlers.")
	sess.AddAssistantMessage("The next step is targeted parsing of score elements and structured data from the observed page.", nil)

	expanded, correction := ContextualizeShortFollowup(sess, "No thanks.")

	if correction {
		t.Fatal("negative continuation should not be treated as correction")
	}
	if expanded != "No thanks." {
		t.Fatalf("negative continuation should pass through, got %q", expanded)
	}
}

func TestContextualizeShortFollowup_StateBasedContinuationDoesNotSwallowExplicitContextCorrection(t *testing.T) {
	sess := newTestSession("s-state-context-correction")
	sess.AddUserMessage("Focus on docs/architecture-gap-report.md and docs/architecture-rules-diagrams.md first")
	sess.AddAssistantMessage("I will focus on docs/architecture-gap-report.md and docs/architecture-rules-diagrams.md, then compare those rules to code paths. Should I proceed with that comparison?", nil)

	content := "The architecture documents are within the code repository you already reviewed"
	expanded, correction := ContextualizeShortFollowup(sess, content)

	if correction {
		t.Fatal("context correction should not be treated as correction turn")
	}
	if expanded != content {
		t.Fatalf("explicit context correction should pass through, got %q", expanded)
	}
}

func TestContextualizeShortFollowup_ExplicitCorrectionContinuation(t *testing.T) {
	sess := newTestSession("s-explicit-correction")
	sess.AddUserMessage("Inspect docs/testing and tell me which section is most relevant to release behavior.")
	sess.AddAssistantMessage("The most relevant session is release-procedure.md because it controls the release flow.", nil)

	expanded, correction := ContextualizeShortFollowup(sess, "section, not session. Continue the same task in one sentence and name one docs/testing file you observed.")

	if !correction {
		t.Fatal("explicit correction follow-up should be treated as correction")
	}
	for _, want := range []string{
		"short correction",
		"continue the same task",
		"keep any explicit output contract",
		"release flow",
		"section, not session",
	} {
		if !strings.Contains(strings.ToLower(expanded), strings.ToLower(want)) {
			t.Fatalf("expanded correction missing %q: %q", want, expanded)
		}
	}
}

func TestContextualizeShortFollowup_IMeantVaultWriteCorrectionIncludesOriginalTask(t *testing.T) {
	sess := newTestSession("s-vault-correction")
	sess.AddUserMessage("Let's start by capturing the Acme interview prep based on my agent workflows whitepaper in a markdown document in my obsidian vault.")
	sess.AddAssistantMessage("As soon as the tool surface opens up again, I'll write exactly this into your vault under Agent Startup Pitch - Memory-Backed Slack Teammate.md.", nil)

	expanded, correction := ContextualizeShortFollowup(sess, "Sorry, i meant you should be able to write the markdown in that vault")

	if !correction {
		t.Fatal("i meant correction should be treated as correction turn")
	}
	for _, want := range []string{
		"Original user task",
		"Acme interview prep",
		"agent workflows whitepaper",
		"Previous assistant reply excerpt",
		"Slack Teammate",
		"preserve the original user task",
	} {
		if !strings.Contains(expanded, want) {
			t.Fatalf("expanded correction missing %q: %q", want, expanded)
		}
	}
}

func TestContextualizeShortFollowup_RetryExplicitPathPreservesBlockedWrite(t *testing.T) {
	sess := newTestSession("s-retry-path")
	sess.AddUserMessage("Draft a short Markdown interview prep note about Acme and agent workflows under /private/roboticus-soak-denied-vault.")
	sess.AddAssistantMessage("I could not complete the requested artifact write. No file or note has been verified as written. If you want me to retry, keep the same document request and provide or confirm the exact path; I should only report success after the write is verified.", nil)

	expanded, correction := ContextualizeShortFollowup(sess, "please retry using the explicit path of /Users/operator/Desktop/My Vault")

	if !correction {
		t.Fatal("explicit path retry should be treated as correction/continuation")
	}
	for _, want := range []string{
		"User clarified how to retry",
		"Original user task",
		"Acme",
		"agent workflows",
		"Resolved pending action",
		"Retry the requested artifact write",
		"do not ask what action to retry",
		"/Users/operator/Desktop/My Vault",
	} {
		if !strings.Contains(expanded, want) {
			t.Fatalf("expanded retry missing %q: %q", want, expanded)
		}
	}
}

func TestContextualizeShortFollowup_NoHistory(t *testing.T) {
	// With no prior reply there is nothing to be sarcastic about, so a bare
	// "sure" is a plain acknowledgement — passthrough, NOT a correction turn.
	// (Pre-2026-06-10 this returned correction=true on the word alone, which is
	// the over-fire the sarcasm grounding removes.)
	sess := newTestSession("s-empty")
	expanded, correction := ContextualizeShortFollowup(sess, "sure")
	if expanded != "sure" {
		t.Errorf("expected passthrough without history, got %q", expanded)
	}
	if correction {
		t.Error("bare acknowledgement with no history is not a correction turn")
	}
}

func newTestSession(id string) *Session {
	return NewSession(id, "test-agent", "Test Agent")
}

// TestExpandShortFollowupClassified_UsesSemanticSocialHead verifies KOP-24: when
// TurnClassification is populated, cl.LeansSocial() replaces the English
// isGreetingOrSocialOpener word list so non-English greetings offer to resume
// pending work instead of auto-executing it.
func TestExpandShortFollowupClassified_UsesSemanticSocialHead(t *testing.T) {
	sess := newTestSession("s-semantic-social")
	sess.AddUserMessage("Send the weekly report.")
	sess.AddAssistantMessage("The next step is to send the weekly report to the team.", nil)

	socialCl := classify.TurnClassification{
		Classified:         true,
		IntentSocialMargin: classify.TurnIntentSocialThreshold + 0.05,
	}
	e := expandShortFollowupClassified(sess, "Bonjour!", nil, socialCl)
	if e.correction {
		t.Fatal("semantic social greeting must not be flagged as correction")
	}
	if !strings.Contains(e.content, "offer to resume that task; do NOT execute it") {
		t.Fatalf("expected semantic social greeting to offer resume without executing, got %q", e.content)
	}
}

func TestExpandShortFollowup_ExplicitImperativeNotHijackedAsSocialGreeting(t *testing.T) {
	sess := newTestSession("s-imp")
	sess.AddUserMessage("Reply with one sentence: confirm you can read this probe.")
	sess.AddAssistantMessage("The next step is to confirm the probe.", nil)

	socialCl := classify.TurnClassification{
		Classified:         true,
		IntentSocialMargin: classify.TurnIntentSocialThreshold + 0.05,
	}
	e := expandShortFollowupClassified(sess, "Reply with one word: confirmed.", nil, socialCl)
	if strings.Contains(e.content, "offer to resume") {
		t.Fatalf("explicit imperative must not be hijacked as a social greeting resume offer: %q", e.content)
	}
	if e.content != "Reply with one word: confirmed." {
		t.Fatalf("explicit imperative content altered: got %q", e.content)
	}
}

func TestIsExplicitImperativeInstruction_PoliteAndDirectiveColon(t *testing.T) {
	for _, wantTrue := range []string{
		"Reply with one word: confirmed.",
		"please delete the old draft",
		"can you fix the failing test",
		"hi, update the config file",
		"Hey! Continue with the deployment",
	} {
		if !isExplicitImperativeInstruction(wantTrue) {
			t.Errorf("isExplicitImperativeInstruction(%q) = false, want true", wantTrue)
		}
	}
	for _, wantFalse := range []string{
		"good morning :)",
		"hey, 9:30 already",
		"hello there",
		"hi!",
	} {
		if isExplicitImperativeInstruction(wantFalse) {
			t.Errorf("isExplicitImperativeInstruction(%q) = true, want false", wantFalse)
		}
	}
}

func TestIsShortExplicitCorrectionFollowup_DoesNotHijackNegatedImperatives(t *testing.T) {
	for _, wantFalse := range []string{
		"Hey, please reply with the exact token SMOKE_RETEST_2_OK and nothing else. Do not call any tools.",
		"I am not sure, can you check?",
		"Please do not overwrite the file.",
	} {
		if isShortExplicitCorrectionFollowup(wantFalse) {
			t.Errorf("isShortExplicitCorrectionFollowup(%q) = true, want false", wantFalse)
		}
	}
	for _, wantTrue := range []string{
		"Madeira, not Madrid.",
		"I meant the staging database.",
		"I mean the second file.",
	} {
		if !isShortExplicitCorrectionFollowup(wantTrue) {
			t.Errorf("isShortExplicitCorrectionFollowup(%q) = false, want true", wantTrue)
		}
	}
}
