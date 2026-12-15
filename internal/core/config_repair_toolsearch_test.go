package core

import "testing"

// #40: an install created before the lean 3-tool base persisted an explicit tool_search.top_k=15
// (the old default), which keeps ~15 tool schemas in every prompt and defeats the lean base the
// responsiveness work established. The config-repairer must migrate ONLY that exact old default
// to the current default, and must NEVER touch an operator's intentional custom value.
func TestProposedConfigRepairs_MigratesStaleToolSearchTopK(t *testing.T) {
	find := func(repairs []ConfigRepair, field string) (ConfigRepair, bool) {
		for _, r := range repairs {
			if r.Field == field {
				return r, true
			}
		}
		return ConfigRepair{}, false
	}
	newDefault := defaultToolSearchConfig().TopK

	stale := DefaultConfig()
	stale.ToolSearch.TopK = legacyDefaultToolSearchTopK // 15
	r, ok := find(proposedConfigRepairsFor(stale), "tool_search.top_k")
	if !ok {
		t.Fatal("a stale top_k=15 must propose a tool_search.top_k repair")
	}
	if r.Current != "15" || r.Proposed != "3" {
		t.Errorf("repair = %+v, want current=15 proposed=3", r)
	}

	// Operator custom value (not the old default) must be left alone — advise, don't parent.
	for _, custom := range []int{0, 3, 8, 20, newDefault} {
		cfg := DefaultConfig()
		cfg.ToolSearch.TopK = custom
		if _, ok := find(proposedConfigRepairsFor(cfg), "tool_search.top_k"); ok {
			t.Errorf("top_k=%d is not the old default and must NOT propose a repair", custom)
		}
	}
}

// End-to-end: confirming the repair surgically rewrites top_k on disk to the lean default,
// preserving the integer scalar (not quoting it). Runs against a throwaway config.
func TestApplyConfigRepairs_RewritesStaleToolSearchTopK(t *testing.T) {
	path := writeTempConfig(t, "[tool_search]\ntop_k = 15\n")

	applied, backup, err := ApplyConfigRepairs(path, true)
	if err != nil {
		t.Fatalf("ApplyConfigRepairs(confirmed): %v", err)
	}
	if backup == "" {
		t.Error("a confirmed rewrite must back up the original")
	}
	var found bool
	for _, r := range applied {
		if r.Field == "tool_search.top_k" && r.Proposed == "3" {
			found = true
		}
	}
	if !found {
		t.Fatalf("applied repairs missing the tool_search.top_k migration: %+v", applied)
	}

	cfg, ok, err := rawPersistedConfig(path)
	if err != nil || !ok {
		t.Fatalf("re-read config: ok=%v err=%v", ok, err)
	}
	if cfg.ToolSearch.TopK != 3 {
		t.Errorf("on-disk tool_search.top_k = %d, want 3", cfg.ToolSearch.TopK)
	}
}

// End-to-end: the agent.autonomy_max_react_turns heal is written to disk, not only proposed.
//
// THE DEFECT THIS CLOSES: the heal proposed 10 -> 0 (auto), but the surgical-edit switch had no case
// for the field, so a confirmed repair aborted with "no surgical edit" and took every other config
// repair in the same pass down with it, including the comment-out of unsupported keys.
func TestApplyConfigRepairs_RewritesInertAutonomyMaxReactTurns(t *testing.T) {
	path := writeTempConfig(t, "[agent]\nautonomy_max_react_turns = 10\n")

	if _, _, err := ApplyConfigRepairs(path, true); err != nil {
		t.Fatalf("ApplyConfigRepairs(confirmed): %v", err)
	}
	cfg, ok, err := rawPersistedConfig(path)
	if err != nil || !ok {
		t.Fatalf("re-read config: ok=%v err=%v", ok, err)
	}
	if cfg.Agent.AutonomyMaxReactTurns != 0 {
		t.Errorf("on-disk agent.autonomy_max_react_turns = %d, want 0 (auto)", cfg.Agent.AutonomyMaxReactTurns)
	}
}
