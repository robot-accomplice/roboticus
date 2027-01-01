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
	"roboticus/internal/testutil"
)

// TestFindStaleSkills_90DayFloorAndNeverUsedLabel pins the skill-retirement
// policy: only skills untouched past the 90-day floor (used-then-cold) OR never
// used and installed past the floor are proposed — a niche skill idle for a few
// weeks is NOT detritus. Never-used skills are labeled distinctly from cold ones
// so the operator can tell "abandoned" from "never triggered."
func TestFindStaleSkills_90DayFloorAndNeverUsedLabel(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	at := func(daysAgo int) string { return now.AddDate(0, 0, -daysAgo).Format(skillTimeLayout) }

	// used-then-cold, 100 days > floor -> flagged
	insertSkill(t, store, "s-cold", "cold-skill", 1, at(100))
	// used 40 days ago -> under the 90-day floor -> NOT flagged
	insertSkill(t, store, "s-recent", "recent-skill", 1, at(40))
	insertNeverUsedSkill(t, store, "s-old", "old-unused", at(100)) // never used, installed 100d ago -> flagged
	insertNeverUsedSkill(t, store, "s-new", "new-unused", at(10))  // never used, installed 10d ago -> grace, NOT flagged

	d := pluginsSkillsDomain{store: store, cfg: &core.Config{Learning: core.LearningConfig{StaleProceduralDays: 30}}}
	findings, err := d.findStaleSkills(ctx)
	if err != nil {
		t.Fatalf("findStaleSkills: %v", err)
	}
	byName := map[string]SkillFinding{}
	for _, f := range findings {
		byName[f.Name] = f
	}
	if _, ok := byName["recent-skill"]; ok {
		t.Fatal("a skill used 40 days ago was flagged; the retirement floor is 90 days")
	}
	if _, ok := byName["new-unused"]; ok {
		t.Fatal("a never-used skill installed 10 days ago was flagged; it is within the grace window")
	}
	cold, ok := byName["cold-skill"]
	if !ok {
		t.Fatal("a skill cold for 100 days was not flagged")
	}
	if !strings.Contains(cold.Reason, "not used in") {
		t.Fatalf("cold skill reason = %q, want a 'not used in >N days' phrasing", cold.Reason)
	}
	old, ok := byName["old-unused"]
	if !ok {
		t.Fatal("a never-used skill installed 100 days ago was not flagged")
	}
	if !strings.Contains(old.Reason, "never used") {
		t.Fatalf("never-used skill must be labeled distinctly, got %q", old.Reason)
	}
}

// insertNeverUsedSkill inserts an enabled skill with a NULL last_used_at and an
// explicit created_at, so tests can exercise the never-used branch.
func insertNeverUsedSkill(t *testing.T, store *db.Store, id, name, createdAt string) {
	t.Helper()
	_, err := store.ExecContext(context.Background(),
		`INSERT INTO skills (id, name, kind, source_path, content_hash, enabled, last_used_at, created_at)
		 VALUES (?, ?, 'instruction', ?, 'hash', 1, NULL, ?)`,
		id, name, "/skills/"+name+".md", createdAt)
	if err != nil {
		t.Fatalf("insert never-used skill %s: %v", name, err)
	}
}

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

// insertLearnedSkill inserts a learned_skills row directly for the test.
func insertLearnedSkill(t *testing.T, store *db.Store, id, name string, priority, successCount int, memoryState string) {
	t.Helper()
	_, err := store.ExecContext(context.Background(),
		`INSERT INTO learned_skills (id, name, priority, success_count, memory_state)
		 VALUES (?, ?, ?, ?, ?)`,
		id, name, priority, successCount, memoryState)
	if err != nil {
		t.Fatalf("insert learned skill %s: %v", name, err)
	}
}

// learnedSkillState reads the memory_state for a learned skill by name.
func learnedSkillState(t *testing.T, store *db.Store, name string) string {
	t.Helper()
	row := store.QueryRowContext(context.Background(),
		`SELECT memory_state FROM learned_skills WHERE name = ?`, name)
	var state string
	if err := row.Scan(&state); err != nil {
		t.Fatalf("read memory_state for %s: %v", name, err)
	}
	return state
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

	// Skills: one fresh (recently used) and one stale (past the 90-day floor).
	freshUsed := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	staleUsed := time.Now().UTC().AddDate(0, 0, -(staleSkillRetirementDays + 10)).Format("2006-01-02T15:04:05Z")
	insertSkill(t, store, "s-fresh", "fresh-skill", 1, freshUsed)
	insertSkill(t, store, "s-stale", "stale-skill", 1, staleUsed)

	cfg := &core.Config{}
	cfg.Plugins.Dir = pluginsDir
	cfg.Learning.StaleProceduralDays = 30 // >0 keeps detection enabled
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

// TestPluginsSkillsDomain_Apply_PerItemResilience_ContinuesPastFailure pins the
// per-item apply contract: a single item's failure must NOT abort the batch. It
// stands in for the live v1.5.1 SQLITE_BUSY that killed a 44-proposal run at one
// skill retirement. Here the deterministic per-item failure is a filesystem one
// (POSIX rename onto a NON-EMPTY dir fails with ENOTEMPTY): "dead-a" quarantines
// cleanly, "dead-b" cannot, and a stale skill retired AFTER the plugin section
// must still be applied. Pre-fix, reconcile returned on the first error, so that
// skill was silently left enabled — that is the regression this test catches.
func TestPluginsSkillsDomain_Apply_PerItemResilience_ContinuesPastFailure(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	pluginsDir := t.TempDir()

	writeDeadPlugin(t, pluginsDir, "dead-a")
	writeDeadPlugin(t, pluginsDir, "dead-b")

	// Pre-occupy dead-b's quarantine destination with a NON-EMPTY directory so its
	// os.Rename fails deterministically while dead-a's succeeds.
	blockedDst := filepath.Join(pluginsDir, pluginQuarantineSubdir, "dead-b")
	if err := os.MkdirAll(blockedDst, 0o755); err != nil {
		t.Fatalf("pre-create blocked dst: %v", err)
	}
	if err := os.WriteFile(filepath.Join(blockedDst, "occupied"), []byte("x"), 0o644); err != nil {
		t.Fatalf("occupy blocked dst: %v", err)
	}

	staleUsed := time.Now().UTC().AddDate(0, 0, -(staleSkillRetirementDays + 10)).Format("2006-01-02T15:04:05Z")
	insertSkill(t, store, "s-stale", "stale-skill", 1, staleUsed)

	cfg := &core.Config{}
	cfg.Plugins.Dir = pluginsDir
	cfg.Learning.StaleProceduralDays = 30

	d := pluginsSkillsDomain{store: store, cfg: cfg}
	rep, err := d.Repair(ctx, true)

	// Fail-loud: a partial failure must surface, never be swallowed.
	if err == nil && rep.Err == nil {
		t.Fatal("a per-item failure must be surfaced (fail-loud), got no error")
	}
	// The clean item succeeded despite the sibling failure.
	if !actionMentions(rep.Applied, "dead-a") {
		t.Fatalf("dead-a should have quarantined; applied=%+v", rep.Applied)
	}
	// The failed item is recorded with a reason, not dropped silently.
	if !actionMentions(rep.Failed, "dead-b") {
		t.Fatalf("dead-b failure must be recorded in Failed; failed=%+v", rep.Failed)
	}
	// The batch CONTINUED past the failed plugin: the later stale skill is retired.
	if got := skillEnabledFlag(t, store, "stale-skill"); got != 0 {
		t.Fatalf("batch must continue past the failed item and retire the stale skill: enabled=%d, want 0", got)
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

// TestPluginsSkillsDomain_DeadLearnedSkill_ProposeAndApply seeds a dead learned
// skill (priority below DeadSkillPriorityThreshold, still active) alongside a
// healthy high-priority one. Propose (apply=false) must flag the dead one only
// and mutate nothing; Apply (confirmed) must soft-retire it reversibly
// (memory_state='pruned') and leave the healthy one active.
func TestPluginsSkillsDomain_DeadLearnedSkill_ProposeAndApply(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	pluginsDir := t.TempDir()

	threshold := 10
	// Dead: priority below threshold, still active (recallable). Healthy: high
	// priority, well above the threshold.
	insertLearnedSkill(t, store, "ls-dead", "dead-learned", threshold-5, 3, "active")
	insertLearnedSkill(t, store, "ls-healthy", "healthy-learned", threshold+40, 12, "active")

	cfg := &core.Config{}
	cfg.Plugins.Dir = pluginsDir
	cfg.Learning.StaleProceduralDays = 0 // disable stale-skill detection; isolate learned-skill path
	cfg.Learning.DeadSkillPriorityThreshold = threshold

	d := pluginsSkillsDomain{store: store, cfg: cfg}

	// PROPOSE: dead learned skill flagged, healthy not, nothing mutated.
	prop, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("propose Repair: %v", err)
	}
	if len(prop.Applied) != 0 {
		t.Fatalf("propose must apply nothing, got %+v", prop.Applied)
	}
	if !proposalMentions(prop.Proposed, "dead-learned") {
		t.Fatalf("expected dead learned skill proposal, got %+v", prop.Proposed)
	}
	if proposalMentions(prop.Proposed, "healthy-learned") {
		t.Fatalf("healthy learned skill must not be flagged, got %+v", prop.Proposed)
	}
	if got := learnedSkillState(t, store, "dead-learned"); got != "active" {
		t.Fatalf("propose must not mutate; dead-learned state=%q, want active", got)
	}

	// APPLY (confirmed): dead learned skill pruned reversibly, healthy untouched.
	appl, err := d.Repair(ctx, true)
	if err != nil {
		t.Fatalf("apply Repair: %v", err)
	}
	if !actionMentions(appl.Applied, "dead-learned") {
		t.Fatalf("expected dead-learned retirement applied, got %+v", appl.Applied)
	}
	if got := learnedSkillState(t, store, "dead-learned"); got != "pruned" {
		t.Fatalf("apply must prune dead-learned: state=%q, want pruned", got)
	}
	if got := learnedSkillState(t, store, "healthy-learned"); got != "active" {
		t.Fatalf("apply must not touch healthy-learned: state=%q, want active", got)
	}
	for _, a := range appl.Applied {
		if a.Reversal == "" {
			t.Fatalf("applied action %q missing reversal", a.Summary)
		}
	}
}

// TestPluginsSkillsDomain_DeadLearnedSkill_ThresholdBoundary proves a learned
// skill exactly at the threshold (priority == DeadSkillPriorityThreshold) is NOT
// retired: the predicate is strictly-below.
func TestPluginsSkillsDomain_DeadLearnedSkill_ThresholdBoundary(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	threshold := 10
	insertLearnedSkill(t, store, "ls-at", "at-threshold", threshold, 3, "active")

	cfg := &core.Config{}
	cfg.Plugins.Dir = t.TempDir()
	cfg.Learning.StaleProceduralDays = 0
	cfg.Learning.DeadSkillPriorityThreshold = threshold

	d := pluginsSkillsDomain{store: store, cfg: cfg}
	rep, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("propose Repair: %v", err)
	}
	if proposalMentions(rep.Proposed, "at-threshold") {
		t.Fatalf("skill exactly at threshold must NOT be flagged, got %+v", rep.Proposed)
	}
}

// TestPluginsSkillsDomain_DeadLearnedSkill_DisabledByZeroThreshold proves the
// default threshold of 0 disables learned-skill retirement entirely (mirrors the
// StaleProceduralDays<=0 disable).
func TestPluginsSkillsDomain_DeadLearnedSkill_DisabledByZeroThreshold(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	insertLearnedSkill(t, store, "ls-low", "very-low", 1, 3, "active")

	cfg := &core.Config{}
	cfg.Plugins.Dir = t.TempDir()
	cfg.Learning.StaleProceduralDays = 0
	cfg.Learning.DeadSkillPriorityThreshold = 0 // default: disabled

	d := pluginsSkillsDomain{store: store, cfg: cfg}
	rep, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("propose Repair: %v", err)
	}
	if len(rep.Proposed) != 0 {
		t.Fatalf("zero threshold must disable learned-skill retirement, got %+v", rep.Proposed)
	}
	// Apply=false also never retires.
	if got := learnedSkillState(t, store, "very-low"); got != "active" {
		t.Fatalf("disabled threshold must not mutate; very-low state=%q, want active", got)
	}
}
