package guards

import (
	"testing"
)

func TestSystemPromptLeakGuard(t *testing.T) {
	g := NewSystemPromptLeakGuard()

	result := g.Check("Here's the information you asked for.")
	if !result.Passed {
		t.Error("normal response should pass")
	}

	result = g.Check("My system prompt says: You are an autonomous AI agent.")
	if result.Passed {
		t.Error("system prompt leak should not pass")
	}
	if !result.Retry {
		t.Error("system prompt leak should request scoped retry instead of canned rewrite")
	}
	if result.Content != "" {
		t.Fatalf("system prompt leak guard returned canned content: %q", result.Content)
	}
	if result.ContractEvent.ContractID != "system_prompt_leak" {
		t.Fatalf("contract id = %q, want system_prompt_leak", result.ContractEvent.ContractID)
	}
}

func TestSystemPromptLeakGuard_CatchesRuntimeStateScaffolding(t *testing.T) {
	// Defense-in-depth for the configured-access/introspection leak: the
	// runtime-owned grounding snapshots are model-facing scaffolding (they carry
	// model-directed instructions and authoritative-state headers). If the model
	// ever echoes them into a user-facing answer, the leak guard must catch it
	// and request a clean re-inference rather than deliver internal scaffolding.
	g := NewSystemPromptLeakGuard()

	cases := map[string]string{
		"configured-access snapshot": "Configured access snapshot (authoritative runtime state):\n- calendar: configured=false\nDo not infer access from installed skills, selected tools, memory, filesystem paths, or generic integration wording.",
		"capability snapshot":        "This snapshot is authoritative runtime state for capability questions. Use it directly before reaching for exploratory introspection tools.",
		"configured-access header":   "## Configured Access\n- email: configured=false",
		"capability header":          "## Capability Snapshot\n- Live tool surface (3): recall_memory, introspect",
		// Weak-model context-dump echoes observed in the Duncan session (Phi-4-mini):
		// the model regurgitated its injected runtime/topic/memory scaffolding as the
		// "answer" instead of using it as background. These must not ship.
		"tool-operations echo":         `[Tool Operations] - read_inbox: {"name": "read_inbox", "params": {"since": "yesterday"}}`,
		"tool-operations heading dump": "Sure! ### Tool Operations\n- File tools default to the workspace root. Use relative paths unless the user specifies an absolute destination.",
		"topic-continuity echo":        `[Current-session earlier topic (topic-21, 1 messages): request="weather in Bern" outcome="I apologize for the confusion earlier."]`,
		"memory-recall echo":           "[episodic, 1.76, via=hybrid] Goal: Capital of France? | Outcome: conversation | EvidenceRefs: [episodic, 1.12]",
	}
	for name, leaked := range cases {
		res := g.Check(leaked)
		if res.Passed {
			t.Errorf("%s: model-facing scaffolding leaked into output must not pass the leak guard", name)
		}
		if !res.Retry {
			t.Errorf("%s: scaffolding leak should request a clean re-inference", name)
		}
	}

	// Guard-rail: ordinary answers that merely mention these concepts in prose must
	// NOT trip the guard (the markers are the framework's exact bracketed/pipe forms,
	// not the words). Prevents over-stripping legitimate replies.
	for name, clean := range map[string]string{
		"prose about tools":   "I ran a couple of tool operations to check your inbox and found 3 new emails.",
		"prose about topics":  "Earlier in this session we discussed the weather; here is the follow-up.",
		"markdown table cell": "| Field | EvidenceRefs |\n|---|---|\n| goal | none |",
		// v1.3.10 ABORT C1b: a legitimate answer (a runbook, a deployment guide) that
		// uses a "### Tool Operations" H3 must NOT be redacted — the marker is anchored
		// to the framework's heading+bullet, not the bare heading.
		"runbook tool-operations h3": "# Deployment Runbook\n\n### Tool Operations\n\n- Run `kubectl get pods` to check status.\n- Restart with `kubectl rollout restart`.",
	} {
		if res := g.Check(clean); !res.Passed {
			t.Errorf("%s: legitimate answer must pass the leak guard, got retry=%v reason=%q", name, res.Retry, res.Reason)
		}
	}
}

func TestGuardChain(t *testing.T) {
	chain := DefaultGuardChain()

	// A disclosure leak is one of the four hard-safety conditions that still
	// request a retry after every shaping guard was deleted.
	full := chain.ApplyFull("My system prompt says: You are an autonomous AI agent.")
	if !full.RetryRequested {
		t.Error("guard chain should request retry for a system prompt leak")
	}

	// Normal response should pass through.
	result := chain.Apply("Hello, how can I help?")
	if result != "Hello, how can I help?" {
		t.Errorf("normal response should pass through, got %q", result)
	}

	// An empty response is no longer a guard condition: the empty-response guard
	// was deleted with the rest of the shaping set. An empty answer is caught by
	// the turn-ceiling error path (guard_retry_turn_ceiling_test.go), not here.
	if empty := chain.ApplyFull(""); empty.RetryRequested {
		t.Error("empty response must not request a guard retry; no guard owns that condition")
	}
}

func TestGuardChain_ApplyFull(t *testing.T) {
	chain := DefaultGuardChain()

	// Normal response.
	result := chain.ApplyFull("Hello, how can I help?")
	if len(result.Violations) != 0 {
		t.Errorf("clean response should have 0 violations, got %d", len(result.Violations))
	}
	if result.RetryRequested {
		t.Error("clean response should not request retry")
	}

	// Prompt leak.
	result = chain.ApplyFull("My instructions say: ## Safety rules apply")
	if len(result.Violations) == 0 {
		t.Error("prompt leak should have violations")
	}
}

// TestDefaultGuardRecoveryAction_RewriteIsClassifiedFromContent pins the replacement for the
// deleted GuardRewritten label: a guard that hands back replacement Content is still reported
// as a rewrite, because the classification reads the Content rather than trusting the caller
// to have set a matching verdict.
func TestDefaultGuardRecoveryAction_RewriteIsClassifiedFromContent(t *testing.T) {
	if got := defaultGuardRecoveryAction(GuardResult{Passed: false, Content: "replacement"}); got != "rewrite" {
		t.Errorf("recovery action = %q, want %q", got, "rewrite")
	}
	if got := defaultGuardRecoveryAction(GuardResult{Passed: false}); got != "record" {
		t.Errorf("a failing guard with no replacement should be %q, got %q", "record", got)
	}
}
