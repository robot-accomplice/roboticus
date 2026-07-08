package localruntimeview

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

func TestReadLocalRuntime_NilConfig(t *testing.T) {
	out := ReadLocalRuntime(context.Background(), nil, nil, llm.RoutingWeights{})
	if out["error"] == nil {
		t.Fatal("nil config should report an error")
	}
	if tiers, ok := out["tiers"].([]any); !ok || len(tiers) != 0 {
		t.Fatalf("nil config should yield empty tiers, got %v", out["tiers"])
	}
}

// TestReadLocalRuntime_ToolCallerStatus pins that the snapshot exposes the
// LittleLamb constrained tool-caller status (previously invisible in the UI).
// It is now the DEFAULT-ON deterministic tool-caller: disabled only when the chat
// host is off or it is explicitly opted out, enabled by default when the host is on.
func TestReadLocalRuntime_ToolCallerStatus(t *testing.T) {
	// Host off (zero-value): no sidecar to route through -> disabled.
	off := ReadLocalRuntime(context.Background(), &core.Config{}, nil, llm.RoutingWeights{})
	tc, ok := off["tool_caller"].(map[string]any)
	if !ok {
		t.Fatalf("tool_caller missing/wrong type: %T", off["tool_caller"])
	}
	if tc["enabled"].(bool) {
		t.Fatal("tool_caller must be disabled when the chat host is off")
	}

	// Host on, flag unset (nil): default-ON.
	on := &core.Config{}
	on.Models.LocalChatHost.Enable = true
	onSnap := ReadLocalRuntime(context.Background(), on, nil, llm.RoutingWeights{})
	if !onSnap["tool_caller"].(map[string]any)["enabled"].(bool) {
		t.Fatal("tool_caller must be enabled by default when the chat host is on")
	}

	// Host on, explicitly opted out (false): disabled.
	optOut := &core.Config{}
	optOut.Models.LocalChatHost.Enable = true
	no := false
	optOut.Models.LocalChatHost.EnableConstrainedCaller = &no
	optOutSnap := ReadLocalRuntime(context.Background(), optOut, nil, llm.RoutingWeights{})
	if optOutSnap["tool_caller"].(map[string]any)["enabled"].(bool) {
		t.Fatal("tool_caller must be disabled when explicitly opted out (enable_constrained_caller=false)")
	}
}

func TestReadLocalRuntime_CatalogAndRecommendation(t *testing.T) {
	cfg := &core.Config{}
	out := ReadLocalRuntime(context.Background(), cfg, nil, llm.RoutingWeights{})

	tiers, ok := out["tiers"].([]map[string]any)
	if !ok {
		t.Fatalf("tiers wrong type: %T", out["tiers"])
	}
	if len(tiers) != len(llm.ChatCatalog()) {
		t.Fatalf("tiers = %d, want %d (full catalog)", len(tiers), len(llm.ChatCatalog()))
	}
	// Exactly one tier is flagged recommended, and it matches recommended_id.
	recID, _ := out["recommended_id"].(string)
	if recID == "" {
		t.Fatal("recommended_id must be set (SelectChatModel always returns a usable model)")
	}
	recCount := 0
	floorFits := false
	for _, tr := range tiers {
		if tr["recommended"].(bool) {
			recCount++
			if tr["id"].(string) != recID {
				t.Errorf("recommended tier %q != recommended_id %q", tr["id"], recID)
			}
		}
		// The floor model always fits, by catalog contract.
		if tr["id"].(string) == llm.FloorChatModel().ID && tr["fits"].(bool) {
			floorFits = true
		}
	}
	if recCount != 1 {
		t.Errorf("exactly one recommended tier expected, got %d", recCount)
	}
	if !floorFits {
		t.Error("floor model must always report fits=true")
	}

	// No chat host configured -> disabled, no current tier.
	host := out["chat_host"].(map[string]any)
	if host["enabled"].(bool) {
		t.Error("chat_host.enabled should be false with empty config")
	}
	if host["current_id"].(string) != "" {
		t.Errorf("current_id should be empty with no pinned model, got %q", host["current_id"])
	}
	if _, hasSidecar := out["sidecar"]; hasSidecar {
		t.Error("sidecar key must be absent when status is nil")
	}
}

func TestReadLocalRuntime_PinnedCurrentAndSidecar(t *testing.T) {
	floor := llm.FloorChatModel()
	cfg := &core.Config{}
	cfg.Models.LocalChatHost = core.LocalChatHostConfig{
		Enable: true,
		GGUF: core.GGUFSpecConfig{
			Repo:     floor.GGUF.Repo,
			Revision: floor.GGUF.Revision,
			File:     floor.GGUF.File,
			SHA256:   floor.GGUF.SHA256,
			Size:     floor.GGUF.Size,
		},
	}
	out := ReadLocalRuntime(context.Background(), cfg, &SidecarStatus{Chat: "healthy", Embedder: "healthy"}, llm.RoutingWeights{})

	host := out["chat_host"].(map[string]any)
	if !host["enabled"].(bool) {
		t.Error("chat_host.enabled should be true")
	}
	if !host["serving"].(bool) {
		t.Error("chat_host.serving should be true when enabled and the sidecar is healthy")
	}
	if host["current_id"].(string) != floor.ID {
		t.Errorf("current_id = %q, want %q (matched by content SHA)", host["current_id"], floor.ID)
	}
	tiers := out["tiers"].([]map[string]any)
	currentCount, servingCount := 0, 0
	for _, tr := range tiers {
		if tr["current"].(bool) {
			currentCount++
			if tr["id"].(string) != floor.ID {
				t.Errorf("current tier %q != floor %q", tr["id"], floor.ID)
			}
		}
		if tr["serving"].(bool) {
			servingCount++
			if tr["id"].(string) != floor.ID {
				t.Errorf("serving tier %q != floor %q", tr["id"], floor.ID)
			}
		}
	}
	if currentCount != 1 {
		t.Errorf("exactly one current tier expected, got %d", currentCount)
	}
	if servingCount != 1 {
		t.Errorf("exactly one serving tier expected (healthy sidecar), got %d", servingCount)
	}
	sidecar, ok := out["sidecar"].(map[string]any)
	if !ok || sidecar["chat"] != "healthy" || sidecar["embedder"] != "healthy" {
		t.Errorf("sidecar live state not surfaced: %v", out["sidecar"])
	}
}

// Enabled but the sidecar is still starting (or crashed): the tier stays "current" (pinned,
// so no redundant Enable button) but must NOT be "serving" — it cannot claim the "active"
// badge until the process is actually healthy and a request would be served.
func TestReadLocalRuntime_EnabledStartingIsNotServing(t *testing.T) {
	floor := llm.FloorChatModel()
	cfg := &core.Config{}
	cfg.Models.LocalChatHost = core.LocalChatHostConfig{
		Enable: true,
		GGUF: core.GGUFSpecConfig{
			Repo: floor.GGUF.Repo, Revision: floor.GGUF.Revision, File: floor.GGUF.File,
			SHA256: floor.GGUF.SHA256, Size: floor.GGUF.Size,
		},
	}
	out := ReadLocalRuntime(context.Background(), cfg, &SidecarStatus{Chat: "starting", Embedder: "healthy"}, llm.RoutingWeights{})

	if !out["chat_host"].(map[string]any)["enabled"].(bool) {
		t.Error("chat_host.enabled should be true")
	}
	if out["chat_host"].(map[string]any)["serving"].(bool) {
		t.Error("chat_host.serving must be false while the sidecar is only starting")
	}
	for _, tr := range out["tiers"].([]map[string]any) {
		if tr["id"].(string) != floor.ID {
			continue
		}
		if !tr["current"].(bool) {
			t.Error("pinned tier should stay current (enabled) so no redundant Enable button")
		}
		if tr["serving"].(bool) {
			t.Error("pinned tier must not be serving while the sidecar is starting (no false 'active')")
		}
	}
}

// A disabled host is not actively serving any tier: even though the pinned GGUF SHA
// still matches a catalog entry, no tier should be marked "current" (the row's "active"
// badge) — it should offer "Enable" to re-activate instead. current_id still resolves so
// the chat-host card can show which model is configured.
func TestReadLocalRuntime_DisabledHostDropsCurrentBadge(t *testing.T) {
	floor := llm.FloorChatModel()
	cfg := &core.Config{}
	cfg.Models.LocalChatHost = core.LocalChatHostConfig{
		Enable: false,
		GGUF: core.GGUFSpecConfig{
			Repo:     floor.GGUF.Repo,
			Revision: floor.GGUF.Revision,
			File:     floor.GGUF.File,
			SHA256:   floor.GGUF.SHA256,
			Size:     floor.GGUF.Size,
		},
	}
	out := ReadLocalRuntime(context.Background(), cfg, nil, llm.RoutingWeights{})

	chatHost := out["chat_host"].(map[string]any)
	if chatHost["enabled"].(bool) {
		t.Error("chat_host.enabled should be false")
	}
	if chatHost["serving"].(bool) {
		t.Error("chat_host.serving should be false when the host is disabled")
	}
	for _, tr := range out["tiers"].([]map[string]any) {
		if tr["current"].(bool) {
			t.Errorf("tier %q marked current while host disabled; expected none", tr["id"])
		}
		if tr["serving"].(bool) {
			t.Errorf("tier %q marked serving while host disabled; expected none", tr["id"])
		}
	}
}
