package pipeline

import (
	"strings"
	"testing"
)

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

func TestIntrospectionShortcut_MatchesWhenCapabilitySummaryPresent(t *testing.T) {
	handler := &IntrospectionShortcut{}
	ctx := &ShortcutContext{CapabilitySummary: "runtime-owned capability summary"}

	for _, input := range []string{
		"use your introspection tool to discover your current subagent functionality and summarize it for me",
		"what can your subagents do?",
		"what tools can you use?",
	} {
		m := handler.TryMatch(input, ctx)
		if m == nil {
			t.Errorf("expected match for %q", input)
		}
	}
}

func TestIntrospectionShortcut_DoesNotMatchWithoutSummary(t *testing.T) {
	handler := &IntrospectionShortcut{}
	if m := handler.TryMatch("what can you do?", &ShortcutContext{}); m != nil {
		t.Fatal("should not match without runtime-owned capability summary")
	}
}

func TestConfiguredAccessShortcut_MatchesWhenAccessSummaryPresent(t *testing.T) {
	handler := &ConfiguredAccessShortcut{}
	ctx := &ShortcutContext{ConfiguredAccessSummary: "configured access snapshot"}

	for _, input := range []string{
		"what access do you currently have to my calendar and email?",
		"can you read my email?",
		"are IMAP and SMTP connected?",
	} {
		m := handler.TryMatch(input, ctx)
		if m == nil {
			t.Errorf("expected configured-access match for %q", input)
		}
	}
}

func TestConfiguredAccessShortcut_DoesNotMatchWithoutSummary(t *testing.T) {
	handler := &ConfiguredAccessShortcut{}
	if m := handler.TryMatch("what access do you currently have to my calendar and email?", &ShortcutContext{}); m != nil {
		t.Fatal("should not match without runtime-owned configured-access summary")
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

func TestDispatchShortcut_IntrospectionWinsForCapabilityQueries(t *testing.T) {
	handlers := DefaultShortcutHandlers()
	result := DispatchShortcut(handlers, "what can your subagents do?", &ShortcutContext{
		AgentName:         "Bot",
		CapabilitySummary: "Enabled subagents: researcher",
	})
	if result == nil {
		t.Fatal("expected a match")
	}
	if result.Handler != "introspection" {
		t.Fatalf("expected introspection handler, got %s", result.Handler)
	}
	if result.Content != "Enabled subagents: researcher" {
		t.Fatalf("unexpected introspection response: %q", result.Content)
	}
}

func TestDispatchShortcut_ConfiguredAccessWinsForCalendarEmailAccess(t *testing.T) {
	handlers := DefaultShortcutHandlers()
	result := DispatchShortcut(handlers, "what access do you currently have to my calendar and email?", &ShortcutContext{
		AgentName:               "Bot",
		CapabilitySummary:       "generic capability summary",
		ConfiguredAccessSummary: "configured access summary",
	})
	if result == nil {
		t.Fatal("expected a match")
	}
	if result.Handler != "configured_access" {
		t.Fatalf("expected configured_access handler, got %s", result.Handler)
	}
	if result.Content != "configured access summary" {
		t.Fatalf("unexpected configured-access response: %q", result.Content)
	}
}

func TestDispatchShortcut_ProductKnowledgeUsesSourceBackedSummary(t *testing.T) {
	handlers := DefaultShortcutHandlers()
	result := DispatchShortcut(handlers, "How do I configure Roboticus mail?", &ShortcutContext{
		ProductKnowledgeSummary: "Source-backed Roboticus product knowledge:\n- Mail and Proton Bridge (docs/wiki/Mail-And-Proton-Bridge.md)",
	})
	if result == nil {
		t.Fatal("expected product knowledge shortcut")
	}
	if result.Handler != "product_knowledge" {
		t.Fatalf("expected product_knowledge handler, got %s", result.Handler)
	}
	if !strings.Contains(result.Content, "docs/wiki/Mail-And-Proton-Bridge.md") {
		t.Fatalf("expected cited source path, got %q", result.Content)
	}
}

func TestDispatchShortcut_ProductKnowledgeDoesNotMatchWithoutSummary(t *testing.T) {
	handlers := DefaultShortcutHandlers()
	result := DispatchShortcut(handlers, "How do I configure Roboticus mail?", &ShortcutContext{})
	if result != nil {
		t.Fatalf("expected no product shortcut without source-backed summary, got %+v", result)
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
