package core

import "testing"

func TestMigrateLegacyBundledChatModelID(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		changed bool
	}{
		{"bundled-chat/bundled-local", "bundled-llama.cpp/bundled-local", true},
		{"bundled-llama.cpp/bundled-local", "bundled-llama.cpp/bundled-local", false}, // already current
		{"openai/gpt-4", "openai/gpt-4", false},                                       // unrelated
		{"", "", false},
	}
	for _, tc := range cases {
		got, changed := migrateLegacyBundledChatModelID(tc.in)
		if got != tc.want || changed != tc.changed {
			t.Errorf("migrateLegacyBundledChatModelID(%q) = (%q, %v), want (%q, %v)", tc.in, got, changed, tc.want, tc.changed)
		}
	}
}

// A config that pinned the local chat host before the provider rename carries
// "bundled-chat/bundled-local" — which no longer resolves (Models UI "no data";
// RouteIsLocal reads it as non-local, bypassing the workspace-judge local guard). The
// config-repairer must propose migrating it to the current provider, and must leave a
// current pin untouched.
func TestProposedConfigRepairs_MigratesLegacyBundledChatPrimary(t *testing.T) {
	find := func(repairs []ConfigRepair, field string) (ConfigRepair, bool) {
		for _, r := range repairs {
			if r.Field == field {
				return r, true
			}
		}
		return ConfigRepair{}, false
	}

	stale := DefaultConfig()
	stale.Models.Primary = "bundled-chat/bundled-local"
	r, ok := find(proposedConfigRepairsFor(stale), "models.primary")
	if !ok {
		t.Fatal("a stale bundled-chat primary must propose a models.primary repair")
	}
	if r.Current != "bundled-chat/bundled-local" || r.Proposed != "bundled-llama.cpp/bundled-local" {
		t.Errorf("repair = %+v, want current=bundled-chat/bundled-local proposed=bundled-llama.cpp/bundled-local", r)
	}

	current := DefaultConfig()
	current.Models.Primary = "bundled-llama.cpp/bundled-local"
	if _, ok := find(proposedConfigRepairsFor(current), "models.primary"); ok {
		t.Error("a current bundled-llama.cpp primary must NOT propose a repair")
	}
}

// End-to-end: confirming the repair must surgically rewrite models.primary on disk to
// the current provider, so RouteIsLocal resolves it and the Models UI stops showing
// "no data". Runs against a throwaway config, never a real instance.
func TestApplyConfigRepairs_RewritesLegacyBundledChatPrimary(t *testing.T) {
	path := writeTempConfig(t, "[models]\nprimary = \"bundled-chat/bundled-local\"\n")

	applied, backup, err := ApplyConfigRepairs(path, true)
	if err != nil {
		t.Fatalf("ApplyConfigRepairs(confirmed): %v", err)
	}
	if backup == "" {
		t.Error("a confirmed rewrite must back up the original")
	}
	var found bool
	for _, r := range applied {
		if r.Field == "models.primary" && r.Proposed == "bundled-llama.cpp/bundled-local" {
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
	if cfg.Models.Primary != "bundled-llama.cpp/bundled-local" {
		t.Errorf("on-disk models.primary = %q, want bundled-llama.cpp/bundled-local", cfg.Models.Primary)
	}
}
