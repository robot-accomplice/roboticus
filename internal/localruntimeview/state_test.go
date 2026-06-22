package localruntimeview

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

func TestReadLocalRuntime_NilConfig(t *testing.T) {
	out := ReadLocalRuntime(context.Background(), nil, nil)
	if out["error"] == nil {
		t.Fatal("nil config should report an error")
	}
	if tiers, ok := out["tiers"].([]any); !ok || len(tiers) != 0 {
		t.Fatalf("nil config should yield empty tiers, got %v", out["tiers"])
	}
}

func TestReadLocalRuntime_CatalogAndRecommendation(t *testing.T) {
	cfg := &core.Config{}
	out := ReadLocalRuntime(context.Background(), cfg, nil)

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
	out := ReadLocalRuntime(context.Background(), cfg, &SidecarStatus{Chat: "running", Embedder: "running"})

	host := out["chat_host"].(map[string]any)
	if !host["enabled"].(bool) {
		t.Error("chat_host.enabled should be true")
	}
	if host["current_id"].(string) != floor.ID {
		t.Errorf("current_id = %q, want %q (matched by content SHA)", host["current_id"], floor.ID)
	}
	tiers := out["tiers"].([]map[string]any)
	currentCount := 0
	for _, tr := range tiers {
		if tr["current"].(bool) {
			currentCount++
			if tr["id"].(string) != floor.ID {
				t.Errorf("current tier %q != floor %q", tr["id"], floor.ID)
			}
		}
	}
	if currentCount != 1 {
		t.Errorf("exactly one current tier expected, got %d", currentCount)
	}
	sidecar, ok := out["sidecar"].(map[string]any)
	if !ok || sidecar["chat"] != "running" || sidecar["embedder"] != "running" {
		t.Errorf("sidecar live state not surfaced: %v", out["sidecar"])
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
	out := ReadLocalRuntime(context.Background(), cfg, nil)

	if out["chat_host"].(map[string]any)["enabled"].(bool) {
		t.Error("chat_host.enabled should be false")
	}
	for _, tr := range out["tiers"].([]map[string]any) {
		if tr["current"].(bool) {
			t.Errorf("tier %q marked current while host disabled; expected none", tr["id"])
		}
	}
}
