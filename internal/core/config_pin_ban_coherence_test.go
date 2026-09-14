package core

import "testing"

// A model that is both routed to and banned must be REPORTED, not silently
// resolved.
//
// Encodes WHY: pin and ban are both deliberate operator acts carrying recorded
// reasons, so the framework cannot know which is stale. Honouring the pin crosses a
// ban the operator justified; honouring the ban defeats an explicit pin. Either
// silent choice hides a real contradiction, which is why detection exists at all.
// The reason travels with the conflict so the alert can say WHY the ban was set
// instead of stating a bare contradiction the operator cannot answer.
func TestPinBanConflicts_ReportsRoutedAndBannedModels(t *testing.T) {
	cfg := &Config{}
	cfg.Models.Primary = "ollama/banned-primary"
	cfg.Models.Fallback = []string{"ollama/healthy", "ollama/benchmark-only"}
	cfg.Models.LocalChatHost.Enable = true
	cfg.Models.LocalChatHost.GGUF.File = "pinned-weights.gguf"
	cfg.Models.Policy = map[string]ModelPolicyConfig{
		"ollama/banned-primary": {State: "disabled", HumanReason: "latency nonviable on this host"},
		"ollama/benchmark-only": {State: "benchmark_only"},
		"ollama/healthy":        {State: "enabled"},
		"pinned-weights.gguf":   {State: "disabled", HumanReason: "quality regression"},
	}

	got := cfg.PinBanConflicts()
	if len(got) != 3 {
		t.Fatalf("conflicts = %d (%v), want 3: banned primary, banned fallback, banned chat-host pin", len(got), got)
	}

	byModel := map[string]PinBanConflict{}
	for _, c := range got {
		byModel[c.Model] = c
	}
	if c := byModel["ollama/banned-primary"]; c.Role != "primary" || c.Reason == "" {
		t.Errorf("primary conflict = %+v; want role=primary carrying the operator's reason", c)
	}
	if c := byModel["ollama/benchmark-only"]; c.Role != "fallback" || c.State != "benchmark_only" {
		t.Errorf("fallback conflict = %+v; benchmark_only also removes a model from live routing", c)
	}
	// The chat-host GGUF pin counts: naming a weight file IS naming a model, and the
	// ban modals must speak about it too.
	if c := byModel["pinned-weights.gguf"]; c.Role != "chat_host_pin" {
		t.Errorf("chat-host pin conflict = %+v; want role=chat_host_pin", c)
	}
}

// A coherent config must produce no alert. Encodes WHY: an alert that fires on a
// healthy config trains the operator to dismiss it, which costs the real one.
func TestPinBanConflicts_SilentWhenCoherent(t *testing.T) {
	cfg := &Config{}
	cfg.Models.Primary = "ollama/healthy"
	cfg.Models.Policy = map[string]ModelPolicyConfig{
		"ollama/healthy": {State: "enabled"},
		"ollama/unused":  {State: "disabled"},
	}
	if got := cfg.PinBanConflicts(); len(got) != 0 {
		t.Fatalf("conflicts = %v, want none: a banned model that is not routed to is not a conflict", got)
	}
}
