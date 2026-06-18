package mechanic

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/testutil"
)

// writeValidPlugin writes a minimal loadable plugin (valid manifest.toml) under
// dir/name and returns its directory.
func writeValidPlugin(t *testing.T, dir, name string) string {
	t.Helper()
	pdir := filepath.Join(dir, name)
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		t.Fatalf("mkdir plugin %s: %v", name, err)
	}
	manifest := "name = \"" + name + "\"\nversion = \"1.0.0\"\ndescription = \"valid test plugin\"\n"
	if err := os.WriteFile(filepath.Join(pdir, "manifest.toml"), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write manifest %s: %v", name, err)
	}
	return pdir
}

// writeDeadPlugin writes an installed-but-not-loadable plugin: a directory under
// dir/name with NO valid manifest, so the registry cannot load it. It is on disk
// (installed) but absent from the loaded registry (orphaned/dead).
func writeDeadPlugin(t *testing.T, dir, name string) string {
	t.Helper()
	pdir := filepath.Join(dir, name)
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		t.Fatalf("mkdir dead plugin %s: %v", name, err)
	}
	// A manifest that fails to parse/validate (missing required version) so the
	// registry skips it — installed on disk but not loadable.
	bad := "this is not a valid manifest = =\n"
	if err := os.WriteFile(filepath.Join(pdir, "manifest.toml"), []byte(bad), 0o644); err != nil {
		t.Fatalf("write dead manifest %s: %v", name, err)
	}
	return pdir
}

// insertSkill inserts a skill row directly into the skills table for the test.
func insertSkill(t *testing.T, store *db.Store, id, name string, enabled int, lastUsed string) {
	t.Helper()
	_, err := store.ExecContext(context.Background(),
		`INSERT INTO skills (id, name, kind, source_path, content_hash, enabled, last_used_at)
		 VALUES (?, ?, 'instruction', ?, 'hash', ?, ?)`,
		id, name, "/skills/"+name+".md", enabled, lastUsed)
	if err != nil {
		t.Fatalf("insert skill %s: %v", name, err)
	}
}

// skillEnabledFlag reads the enabled flag for a skill by name.
func skillEnabledFlag(t *testing.T, store *db.Store, name string) int {
	t.Helper()
	row := store.QueryRowContext(context.Background(),
		`SELECT enabled FROM skills WHERE name = ?`, name)
	var enabled int
	if err := row.Scan(&enabled); err != nil {
		t.Fatalf("read enabled for %s: %v", name, err)
	}
	return enabled
}

// proposalMentions reports whether any action summary contains the substring.
func proposalMentions(actions []Action, substr string) bool {
	return actionMentions(actions, substr)
}

func actionMentions(actions []Action, substr string) bool {
	for _, a := range actions {
		if strings.Contains(a.Summary, substr) {
			return true
		}
	}
	return false
}

// TestPluginsSkillsDomain_ProposeAndApply seeds an installed-but-not-loadable
// plugin, a stale skill (past StaleProceduralDays), and a valid plugin/skill.
// Propose mode (apply=false) must flag the dead plugin + stale skill, leave the
// valid ones, and mutate NOTHING. Apply mode (apply=true) must retire the stale
// skill (enabled=0, reversible) and surface the plugin reconciliation while
// leaving valid rows untouched.
func TestPluginsSkillsDomain_ProposeAndApply(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	pluginsDir := t.TempDir()

	// Plugins: one valid (loadable), one dead (on disk, not loadable).
	writeValidPlugin(t, pluginsDir, "goodplugin")
	writeDeadPlugin(t, pluginsDir, "deadplugin")

	// Skills: one fresh (recently used) and one stale (used long ago).
	staleDays := 30
	freshUsed := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	staleUsed := time.Now().UTC().AddDate(0, 0, -(staleDays + 10)).Format("2006-01-02T15:04:05Z")
	insertSkill(t, store, "s-fresh", "fresh-skill", 1, freshUsed)
	insertSkill(t, store, "s-stale", "stale-skill", 1, staleUsed)

	cfg := &core.Config{}
	cfg.Plugins.Dir = pluginsDir
	cfg.Learning.StaleProceduralDays = staleDays
	cfg.Learning.DeadSkillPriorityThreshold = 0

	d := pluginsSkillsDomain{store: store, cfg: cfg}

	// PROPOSE mode: nothing applied, dead plugin + stale skill proposed.
	prop, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("propose Repair: %v", err)
	}
	if len(prop.Applied) != 0 {
		t.Fatalf("propose must apply nothing, got %d applied: %+v", len(prop.Applied), prop.Applied)
	}
	if !proposalMentions(prop.Proposed, "deadplugin") {
		t.Fatalf("expected dead plugin proposal, got %+v", prop.Proposed)
	}
	if !proposalMentions(prop.Proposed, "stale-skill") {
		t.Fatalf("expected stale skill retirement proposal, got %+v", prop.Proposed)
	}
	if proposalMentions(prop.Proposed, "fresh-skill") || proposalMentions(prop.Proposed, "goodplugin") {
		t.Fatalf("valid plugin/skill must not be flagged, got %+v", prop.Proposed)
	}
	// Propose mutated nothing: stale skill still enabled.
	if got := skillEnabledFlag(t, store, "stale-skill"); got != 1 {
		t.Fatalf("propose must not mutate; stale-skill enabled=%d, want 1", got)
	}

	// APPLY mode (confirmed): stale skill retired enabled=0, fresh untouched.
	appl, err := d.Repair(ctx, true)
	if err != nil {
		t.Fatalf("apply Repair: %v", err)
	}
	if !actionMentions(appl.Applied, "stale-skill") {
		t.Fatalf("expected stale-skill retirement applied, got %+v", appl.Applied)
	}
	if got := skillEnabledFlag(t, store, "stale-skill"); got != 0 {
		t.Fatalf("apply must retire stale-skill: enabled=%d, want 0", got)
	}
	if got := skillEnabledFlag(t, store, "fresh-skill"); got != 1 {
		t.Fatalf("apply must not touch fresh-skill: enabled=%d, want 1", got)
	}
	// Reversibility: every applied skill retirement must carry a reversal note.
	for _, a := range appl.Applied {
		if a.Reversal == "" {
			t.Fatalf("applied action %q missing reversal", a.Summary)
		}
	}
}

// TestPluginsSkillsDomain_HealthyProposesNothing proves a clean install (a valid
// loadable plugin + a fresh skill, no thresholds breached) proposes nothing.
func TestPluginsSkillsDomain_HealthyProposesNothing(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	pluginsDir := t.TempDir()
	writeValidPlugin(t, pluginsDir, "goodplugin")
	insertSkill(t, store, "s-fresh", "fresh-skill", 1,
		time.Now().UTC().Format("2006-01-02T15:04:05Z"))

	cfg := &core.Config{}
	cfg.Plugins.Dir = pluginsDir
	cfg.Learning.StaleProceduralDays = 30

	d := pluginsSkillsDomain{store: store, cfg: cfg}
	rep, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("Repair: %v", err)
	}
	if len(rep.Proposed) != 0 {
		t.Fatalf("healthy install must propose nothing, got %+v", rep.Proposed)
	}
}
