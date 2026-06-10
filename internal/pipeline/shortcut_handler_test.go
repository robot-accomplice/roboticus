package pipeline

import (
	"strings"
	"testing"
)

func TestDefaultShortcuts_DoNotAnswerRuntimeStateQueries(t *testing.T) {
	// Intent: configured-access and introspection questions must NOT be answered
	// by a canned shortcut that returns runtime-owned grounding scaffolding
	// verbatim. That scaffolding is model-facing context (it even contains the
	// model-directed line "Do not infer access from installed skills..."); when a
	// shortcut emits it directly it leaks internal scaffolding to the user. The
	// fix routes these turns to the grounded model instead, so DispatchShortcut
	// must return nil for them even when the runtime summaries are populated.
	ctx := &ShortcutContext{
		CapabilitySummary:       "## Capability Snapshot\nthis is authoritative runtime state",
		ConfiguredAccessSummary: "Configured access snapshot (authoritative runtime state):\n- calendar: configured=false",
	}
	for _, query := range []string{
		"do I have calendar access configured",
		"is my email connected",
		"what tools do you have available",
		"introspect your capabilities",
	} {
		if result := DispatchShortcut(DefaultShortcutHandlers(), query, ctx); result != nil {
			t.Errorf("query %q should route to the grounded model, but shortcut %q answered with canned runtime scaffolding", query, result.Handler)
		}
	}
}

func TestAcknowledgementShortcut_BasicMatches(t *testing.T) {
	for _, input := range []string{"ok", "thanks", "got it", "ty", "cool", "np"} {
		if !isAcknowledgementLike(input) {
			t.Errorf("expected acknowledgement classifier to catch %q", input)
		}
	}
}

func TestAcknowledgementShortcut_SkipsOnCorrectionTurn(t *testing.T) {
	handler := &AcknowledgementShortcut{}
	ctx := &ShortcutContext{CorrectionTurn: true}

	m := handler.TryMatch("sure", ctx)
	if m != nil {
		t.Error("should not match on correction turn")
	}
}

func TestAcknowledgementShortcut_SkipsOnDelegation(t *testing.T) {
	handler := &AcknowledgementShortcut{}
	ctx := &ShortcutContext{DelegationProvenance: true}

	m := handler.TryMatch("ok", ctx)
	if m != nil {
		t.Error("should not match on delegated turn")
	}
}

func TestDirectedAcknowledgementShortcut_MatchesExplicitAcknowledgementRequest(t *testing.T) {
	handler := &DirectedAcknowledgementShortcut{}
	ctx := &ShortcutContext{}

	m := handler.TryMatch("Good evening Duncan. Acknowledge this request in one sentence, then wait.", ctx)
	if m == nil {
		t.Fatal("expected explicit directed acknowledgement shortcut")
	}
	resp := handler.Respond("", ctx)
	if resp != "Acknowledged; standing by." {
		t.Fatalf("unexpected directed acknowledgement response %q", resp)
	}
}

func TestIdentityShortcut_Matches(t *testing.T) {
	handler := &IdentityShortcut{}
	ctx := &ShortcutContext{AgentName: "TestBot"}

	for _, input := range []string{"who are you", "who are you?", "what are you?"} {
		m := handler.TryMatch(input, ctx)
		if m != nil {
			t.Errorf("identity shortcut should be disabled for %q", input)
		}
	}

	m := handler.TryMatch("tell me about yourself", ctx)
	if m != nil {
		t.Error("should not match non-identity query")
	}
}

func TestHelpShortcut_Matches(t *testing.T) {
	handler := &HelpShortcut{}

	for _, input := range []string{"help", "/help"} {
		m := handler.TryMatch(input, nil)
		if m != nil {
			t.Errorf("help shortcut should be disabled for %q", input)
		}
	}
}

func TestCronMutationContractShortcut_MatchesMissingTask(t *testing.T) {
	handler := &CronMutationContractShortcut{}
	match := handler.TryMatch("schedule a cron job that runs every 5 minutes and tell me exactly what was scheduled", &ShortcutContext{})
	if match == nil {
		t.Fatal("expected under-specified cron create request to match")
	}
	if match.Handler != "cron_mutation_contract" {
		t.Fatalf("unexpected handler: %s", match.Handler)
	}
	resp := handler.Respond("", &ShortcutContext{})
	if !strings.Contains(resp, "no task or command") {
		t.Fatalf("response should identify missing task/payload, got %q", resp)
	}
}

func TestCronMutationContractShortcut_AllowsSpecifiedTask(t *testing.T) {
	handler := &CronMutationContractShortcut{}
	match := handler.TryMatch("schedule a cron job named quiet ticker every 5 minutes with the plain task payload record tick and tell me exactly what was scheduled", &ShortcutContext{})
	if match != nil {
		t.Fatalf("fully specified cron task should not short-circuit: %+v", match)
	}
}

// Regression for the live over-fire: a cron whose task is stated as an
// infinitive-of-purpose ("...to summarize overnight alerts") is fully specified
// even though "summarize" is not in the taskMarkers verb enumeration. It must
// NOT be refused as under-specified. The verb enumeration can never be
// exhaustive; the " to <verb phrase>" purpose clause is the systemic catch.
func TestCronMutationContractShortcut_AllowsPurposeClauseTask(t *testing.T) {
	handler := &CronMutationContractShortcut{}
	for _, prompt := range []string{
		"create a cron job every morning to summarize overnight alerts",
		"schedule a daily cron to compile the weekly digest",
		"set up a cron every hour to reconcile the ledger",
	} {
		if match := handler.TryMatch(prompt, &ShortcutContext{}); match != nil {
			t.Errorf("purpose-clause cron must not short-circuit as under-specified: %q -> %+v", prompt, match)
		}
	}
}

func TestCronMutationContractShortcut_DoesNotTreatCronInventoryAsCreate(t *testing.T) {
	handler := &CronMutationContractShortcut{}
	prompts := []string{
		"Please provide an inventory of the cron jobs that are or were scheduled for today",
		"list the existing cronjobs",
		"you can investigate each of them to see if they do different things",
	}
	for _, prompt := range prompts {
		if match := handler.TryMatch(prompt, &ShortcutContext{}); match != nil {
			t.Fatalf("cron inventory prompt should not short-circuit as missing create task: %q -> %+v", prompt, match)
		}
	}
}

func TestDispatchShortcut_PicksHighestConfidence(t *testing.T) {
	handlers := DefaultShortcutHandlers()

	result := DispatchShortcut(handlers, "who are you", &ShortcutContext{AgentName: "Bot"})
	if result != nil {
		t.Fatalf("expected no match for disabled canned shortcut, got %+v", result)
	}
}

func TestDispatchShortcut_DoesNotShortcutProductKnowledge(t *testing.T) {
	handlers := DefaultShortcutHandlers()
	result := DispatchShortcut(handlers, "How do I configure Roboticus mail?", &ShortcutContext{
		CapabilitySummary: "generic capability summary",
	})
	if result != nil {
		t.Fatalf("product knowledge must be tool-mediated, not shortcut-mediated: %+v", result)
	}
}

func TestDispatchShortcut_NoMatch(t *testing.T) {
	handlers := DefaultShortcutHandlers()

	result := DispatchShortcut(handlers, "explain quantum entanglement", &ShortcutContext{})
	if result != nil {
		t.Error("should not match non-shortcut content")
	}
}

func TestDispatchShortcut_CorrectionTurnBlocksAcknowledgement(t *testing.T) {
	handlers := DefaultShortcutHandlers()
	ctx := &ShortcutContext{CorrectionTurn: true}

	// "sure" would normally match acknowledgement, but correction_turn blocks it.
	result := DispatchShortcut(handlers, "sure", ctx)
	if result != nil {
		t.Error("should not match acknowledgement on correction turn")
	}
}
