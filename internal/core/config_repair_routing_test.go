package core

import "testing"

func TestMigrateLegacyBundledChatModelID(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		changed bool
	}{
		// The retired "bundled-local" placeholder heals to the real packaged-floor route
		// under EITHER prefix — no vestige of the opaque token survives.
		{"bundled-chat/bundled-local", BundledChatCanonicalPrimary, true},
		{"bundled-llama.cpp/bundled-local", BundledChatCanonicalPrimary, true},
		// A real pinned model is preserved; only the legacy provider prefix modernizes.
		{"bundled-chat/Custom-3B-Q4_K_M.gguf", "bundled-llama.cpp/Custom-3B-Q4_K_M.gguf", true},
		// A current-prefix real pin is already valid — untouched.
		{"bundled-llama.cpp/Custom-3B-Q4_K_M.gguf", "bundled-llama.cpp/Custom-3B-Q4_K_M.gguf", false},
		{"openai/gpt-4", "openai/gpt-4", false}, // unrelated
		{"", "", false},
	}
	for _, tc := range cases {
		got, changed := migrateLegacyBundledChatModelID(tc.in)
		if got != tc.want || changed != tc.changed {
			t.Errorf("migrateLegacyBundledChatModelID(%q) = (%q, %v), want (%q, %v)", tc.in, got, changed, tc.want, tc.changed)
		}
	}
}

// A config carrying the retired bundled-local placeholder — under the legacy
// "bundled-chat/" prefix OR the current "bundled-llama.cpp/" prefix — must propose a
// repair that heals it to the REAL packaged-floor route, so models.primary names the
// actual model instead of an opaque token. A current pin naming a real model is left
// untouched.
func TestProposedConfigRepairs_MigratesLegacyBundledChatPrimary(t *testing.T) {
	find := func(repairs []ConfigRepair, field string) (ConfigRepair, bool) {
		for _, r := range repairs {
			if r.Field == field {
				return r, true
			}
		}
		return ConfigRepair{}, false
	}

	for _, current := range []string{"bundled-chat/bundled-local", "bundled-llama.cpp/bundled-local"} {
		stale := DefaultConfig()
		stale.Models.Primary = current
		r, ok := find(proposedConfigRepairsFor(stale), "models.primary")
		if !ok {
			t.Fatalf("a %q primary must propose a models.primary repair", current)
		}
		if r.Current != current || r.Proposed != BundledChatCanonicalPrimary {
			t.Errorf("repair = %+v, want current=%q proposed=%q", r, current, BundledChatCanonicalPrimary)
		}
	}

	valid := DefaultConfig()
	valid.Models.Primary = "bundled-llama.cpp/Custom-3B-Q4_K_M.gguf"
	if _, ok := find(proposedConfigRepairsFor(valid), "models.primary"); ok {
		t.Error("a current bundled-llama.cpp primary naming a real model must NOT propose a repair")
	}

	// Pin-aware: a placeholder primary with a real local_chat_host pin heals to the PIN,
	// not the packaged floor, so the healed primary matches what the host actually serves.
	pinned := DefaultConfig()
	pinned.Models.Primary = "bundled-chat/bundled-local"
	pinned.Models.LocalChatHost.GGUF.File = "gemma-4-12b-it-qat-q4_0.gguf"
	r, ok := find(proposedConfigRepairsFor(pinned), "models.primary")
	if !ok || r.Proposed != "bundled-llama.cpp/gemma-4-12b-it-qat-q4_0.gguf" {
		t.Errorf("pinned heal = %+v, want proposed=bundled-llama.cpp/gemma-4-12b-it-qat-q4_0.gguf", r)
	}
}

// End-to-end: confirming the repair must surgically rewrite models.primary on disk to
// the current provider, so RouteIsLocal resolves it and the Models UI stops showing
// "no data". Runs against a throwaway config, never a real instance.
func TestApplyConfigRepairs_RewritesLegacyBundledChatPrimary(t *testing.T) {
	// local_chat_host.enable=true so the migrated config is COHERENT: a bundled route
	// with the host disabled is the littlelamb footgun that validateModelsCoherence now
	// rejects, and ApplyConfigRepairs validates the repaired config before writing it.
	// This test exercises prefix REWRITE, not the enable footgun, so it must start coherent.
	path := writeTempConfig(t, "[models]\nprimary = \"bundled-chat/bundled-local\"\n\n[models.local_chat_host]\nenable = true\n")

	applied, backup, err := ApplyConfigRepairs(path, true)
	if err != nil {
		t.Fatalf("ApplyConfigRepairs(confirmed): %v", err)
	}
	if backup == "" {
		t.Error("a confirmed rewrite must back up the original")
	}
	var found bool
	for _, r := range applied {
		if r.Field == "models.primary" && r.Proposed == BundledChatCanonicalPrimary {
			found = true
		}
	}
	if !found {
		t.Fatalf("applied repairs missing the models.primary migration: %+v", applied)
	}

	cfg, ok, err := rawPersistedConfig(path)
	if err != nil || !ok {
		t.Fatalf("re-read config: ok=%v err=%v", ok, err)
	}
	if cfg.Models.Primary != BundledChatCanonicalPrimary {
		t.Errorf("on-disk models.primary = %q, want %q", cfg.Models.Primary, BundledChatCanonicalPrimary)
	}
}
