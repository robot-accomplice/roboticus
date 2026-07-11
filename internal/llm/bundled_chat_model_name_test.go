package llm

import (
	"strings"
	"testing"

	"roboticus/internal/core"
)

// #28: the bundled chat host must report the REAL model, not the hardcoded "bundled-local"
// placeholder (Jon cited this 3x). The routing/display token is derived from the resolved GGUF
// filename; the placeholder is used only when nothing is resolvable. Encodes WHY: a user reading
// /status or /model should see the actual model serving their turns.
func TestBundledChatModelToken_UsesRealGGUF(t *testing.T) {
	spec := GGUFSpec{File: "Qwen2.5-7B-Instruct-Q4_K_M.gguf"}
	if got := SidecarChatModelToken(spec); got != spec.File {
		t.Errorf("model token should be the real GGUF filename, got %q", got)
	}
	routeSpec := SidecarChatRoutingSpecForSpec(spec)
	if !strings.HasSuffix(routeSpec, "/"+spec.File) {
		t.Errorf("routing spec should carry the real model, got %q", routeSpec)
	}
	if strings.Contains(routeSpec, "bundled-local") {
		t.Errorf("routing spec must never report the retired bundled-local placeholder: %q", routeSpec)
	}
	// Provider prefix is preserved so IsBundledChatRoute still recognizes the route.
	if !IsBundledChatRoute(routeSpec) {
		t.Errorf("real-model routing spec must still be recognized as the bundled route: %q", routeSpec)
	}

	// No GGUF resolvable => fall back to the packaged-floor GGUF's REAL filename, never a
	// placeholder. The host always reports a real model name.
	if got := SidecarChatModelToken(GGUFSpec{}); got != BundledChatGGUF.File {
		t.Errorf("empty spec should fall back to the packaged-floor GGUF filename, got %q", got)
	}
}

// BundledChatFloorSpec names the model that WOULD serve even before the host is enabled, so the
// last-resort route displays honestly: operator-configured GGUF wins, else the packaged floor.
func TestBundledChatFloorSpec_ResolvesConfiguredOrFloor(t *testing.T) {
	if got := BundledChatFloorSpec(nil); got.File != BundledChatGGUF.File {
		t.Errorf("nil cfg should resolve to the packaged floor, got %q", got.File)
	}
	cfg := &core.Config{}
	cfg.Models.LocalChatHost.GGUF.Repo = "acme/Custom-3B-GGUF"
	cfg.Models.LocalChatHost.GGUF.Revision = "main"
	cfg.Models.LocalChatHost.GGUF.File = "Custom-3B-Q4_K_M.gguf"
	cfg.Models.LocalChatHost.GGUF.SHA256 = "deadbeef"
	if got := BundledChatFloorSpec(cfg); got.File != "Custom-3B-Q4_K_M.gguf" {
		t.Errorf("configured GGUF should win, got %q", got.File)
	}
}
