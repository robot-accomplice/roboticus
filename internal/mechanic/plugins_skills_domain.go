// plugins_skills_domain.go — Mechanic PLUGINS/SKILLS domain (v1.3.0).
//
// pluginsSkillsDomain is the TierProposeOnly repair domain that reconciles the
// agent's capability layer: installed plugins vs the loadable registry, and the
// skills catalog vs the `skills` table. It is sensitive (it can quarantine a
// plugin install and retire a skill), so it NEVER auto-applies: apply=false
// proposes only (pure detection, no mutation); apply=true acts only after
// operator confirmation and only REVERSIBLY (skills enabled=0; plugin dirs MOVED
// to a quarantine sibling, never hard-deleted).
//
// REUSE (no re-parsing of plugin/skill formats here):
//   - Plugins: pluginstate.ListInstalled(cfg) is the single source of loadable
//     plugin inventory (it builds the manifest-backed registry the daemon uses).
//     A plugin DIRECTORY present on disk but absent from that inventory is
//     "installed but not loadable" — the registry skips unparseable manifests.
//   - Skills: the `skills` DB table (enabled flag). Staleness uses a 90-day
//     retirement floor (staleSkillRetirementDays); Learning.StaleProceduralDays<=0
//     disables detection. Retirement is the same enabled=0 toggle db.Installer
//     uses, applied here in propose-only form.
//   - Learned skills: the `learned_skills` DB table (priority + memory_state).
//     A still-active row whose priority fell below
//     Learning.DeadSkillPriorityThreshold is dead-by-priority and a retirement
//     candidate. Retirement reuses the session governor's reversible soft-marker
//     (memory_state='pruned'), which procedural recall already excludes.

package mechanic

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/plugin"
	"roboticus/internal/pluginstate"
)

const (
	// pluginQuarantineSubdir is the sibling dir (under the plugins dir) where a
	// dead/unloadable plugin install is MOVED on apply. Mirrors the workspace and
	// DB-hygiene quarantine precedent so reconciliation is reversible. Single source
	// of truth in internal/plugin so the registry scan skips the same dir it moves to.
	pluginQuarantineSubdir = plugin.QuarantineSubdir
	// skillTimeLayout matches the skills table's text timestamp format.
	skillTimeLayout = "2006-01-02T15:04:05Z"
	// staleSkillRetirementDays is the age past which an ENABLED skill with no recent
	// use is proposed for retirement. Deliberately more conservative than the
	// procedural-memory hygiene sweep (Learning.StaleProceduralDays, 30d): a niche
	// skill can legitimately sit idle for weeks between the situations that trigger
	// it, so it is only flagged after 90 days. A never-used skill is flagged only
	// once it is this old since install (created_at), never right after install.
	staleSkillRetirementDays = 90
	// learnedSkillActiveState / learnedSkillPrunedState are the learned_skills
	// memory_state values. A retired learned skill is soft-marked 'pruned' (the
	// established reversible convention used by the session governor and excluded
	// by procedural recall), never hard-deleted. Reversal restores 'active'.
	learnedSkillActiveState = "active"
	learnedSkillPrunedState = "pruned"
)

// pluginsSkillsDomain reconciles plugins and skills. cfg supplies the plugins
// dir + learning thresholds; store is the skills table owner.
type pluginsSkillsDomain struct {
	store *db.Store
	cfg   *core.Config
}

func (d pluginsSkillsDomain) Name() string   { return DomainPluginsSkills }
func (d pluginsSkillsDomain) Tier() RiskTier { return TierProposeOnly }

// PluginFinding is one reconciliation candidate: a plugin dir on disk that the
// registry could not load (dead/orphaned).
type PluginFinding struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
}

// SkillFinding is one skill flagged for retirement (stale past the threshold).
type SkillFinding struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	LastUsed string `json:"last_used,omitempty"`
	Reason   string `json:"reason"`
}

// LearnedSkillFinding is one learned_skills row flagged for retirement: dead by
// priority (priority < Learning.DeadSkillPriorityThreshold) while still active.
type LearnedSkillFinding struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Priority int    `json:"priority"`
	Reason   string `json:"reason"`
}

// PluginsSkillsReport is the typed Detail of a pass: the plugin, catalog-skill,
// and learned-skill findings (proposed or, on apply, the ones acted upon).
type PluginsSkillsReport struct {
	Plugins       []PluginFinding       `json:"plugins,omitempty"`
	Skills        []SkillFinding        `json:"skills,omitempty"`
	LearnedSkills []LearnedSkillFinding `json:"learned_skills,omitempty"`
}

// Repair detects dead plugins + stale skills. apply=false proposes only and
// mutates nothing; apply=true (confirmed) quarantines dead plugin dirs and sets
// enabled=0 on stale skills (both reversible). It is idempotent. apply=true here
// reconciles EVERY detected item (wholesale); the runner routes a confirmed apply
// with a per-item Selection through RepairSelected instead.
func (d pluginsSkillsDomain) Repair(ctx context.Context, apply bool) (DomainReport, error) {
	if !apply {
		return d.propose(ctx)
	}
	return d.applySelected(ctx, nil)
}

// RepairSelected is the subset-apply variant (selectiveRepairer): it reconciles
// only the detected items the operator accepted, keyed by Action.Key. A nil
// Selection reconciles everything (identical to Repair(ctx, true)).
func (d pluginsSkillsDomain) RepairSelected(ctx context.Context, sel Selection) (DomainReport, error) {
	return d.applySelected(ctx, sel)
}

// propose runs pure detection and renders the per-item proposals (no mutation).
func (d pluginsSkillsDomain) propose(ctx context.Context) (DomainReport, error) {
	report := DomainReport{Domain: d.Name(), Tier: d.Tier()}
	deadPlugins, staleSkills, deadLearned, err := d.detect(ctx)
	if err != nil {
		report.Err = err
		return report, err
	}
	report.Proposed = proposePluginsSkills(deadPlugins, staleSkills, deadLearned)
	report.Detail = PluginsSkillsReport{Plugins: deadPlugins, Skills: staleSkills, LearnedSkills: deadLearned}
	return report, nil
}

// applySelected re-detects, narrows each finding class to the accepted keys (nil
// sel accepts all), then reconciles reversibly: quarantine dead plugin dirs,
// disable stale catalog skills, and prune dead-by-priority learned skills. It
// reaches here ONLY after the runner verified operator confirmation.
func (d pluginsSkillsDomain) applySelected(ctx context.Context, sel Selection) (DomainReport, error) {
	report := DomainReport{Domain: d.Name(), Tier: d.Tier()}
	deadPlugins, staleSkills, deadLearned, err := d.detect(ctx)
	if err != nil {
		report.Err = err
		return report, err
	}
	deadPlugins = selectedPlugins(deadPlugins, sel)
	staleSkills = selectedSkills(staleSkills, sel)
	deadLearned = selectedLearned(deadLearned, sel)

	applied, failed, reconciledPlugins, retiredSkills, retiredLearned, err := d.reconcile(ctx, deadPlugins, staleSkills, deadLearned)
	report.Applied = applied
	report.Failed = failed
	report.Detail = PluginsSkillsReport{Plugins: reconciledPlugins, Skills: retiredSkills, LearnedSkills: retiredLearned}
	report.Err = err
	return report, err
}

// detect runs the three pure detectors used by both the propose and apply paths,
// failing loud on the first error.
func (d pluginsSkillsDomain) detect(ctx context.Context) ([]PluginFinding, []SkillFinding, []LearnedSkillFinding, error) {
	deadPlugins, err := d.findDeadPlugins()
	if err != nil {
		return nil, nil, nil, err
	}
	staleSkills, err := d.findStaleSkills(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	deadLearned, err := d.findDeadLearnedSkills(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	return deadPlugins, staleSkills, deadLearned, nil
}

// pluginKey / skillKey / learnedSkillKey derive an item's stable Selection key.
// They are the SINGLE source of the key format shared by the propose renderer and
// the apply-side filters, so a key selected during propose names the same item on
// apply. Skills and learned skills key on their immutable DB id (names are not
// guaranteed unique); plugins key on their on-disk directory name.
func pluginKey(name string) string     { return "plugin:" + name }
func skillKey(id string) string        { return "skill:" + id }
func learnedSkillKey(id string) string { return "learned:" + id }

func selectedPlugins(in []PluginFinding, sel Selection) []PluginFinding {
	if sel == nil {
		return in
	}
	var out []PluginFinding
	for _, p := range in {
		if sel.Accepts(pluginKey(p.Name)) {
			out = append(out, p)
		}
	}
	return out
}

func selectedSkills(in []SkillFinding, sel Selection) []SkillFinding {
	if sel == nil {
		return in
	}
	var out []SkillFinding
	for _, s := range in {
		if sel.Accepts(skillKey(s.ID)) {
			out = append(out, s)
		}
	}
	return out
}

func selectedLearned(in []LearnedSkillFinding, sel Selection) []LearnedSkillFinding {
	if sel == nil {
		return in
	}
	var out []LearnedSkillFinding
	for _, ls := range in {
		if sel.Accepts(learnedSkillKey(ls.ID)) {
			out = append(out, ls)
		}
	}
	return out
}

// findDeadPlugins compares plugin DIRECTORIES on disk against the loadable
// registry inventory (pluginstate.ListInstalled). A dir present on disk but
// absent from the inventory is installed-but-not-loadable. The quarantine dir
// and dotdirs are skipped.
func (d pluginsSkillsDomain) findDeadPlugins() ([]PluginFinding, error) {
	if d.cfg == nil {
		return nil, nil
	}
	dir := strings.TrimSpace(d.cfg.Plugins.Dir)
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("plugins/skills domain: read plugins dir %q: %w", dir, err)
	}

	loadable, err := loadablePluginNames(d.cfg)
	if err != nil {
		return nil, err
	}

	var dead []PluginFinding
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == pluginQuarantineSubdir || strings.HasPrefix(name, ".") {
			continue
		}
		if _, ok := loadable[name]; ok {
			continue
		}
		dead = append(dead, PluginFinding{Name: name, Dir: filepath.Join(dir, name)})
	}
	return dead, nil
}

// loadablePluginNames returns the set of plugin names the registry successfully
// loaded, via the shared pluginstate inventory builder (no re-parsing here).
func loadablePluginNames(cfg *core.Config) (map[string]struct{}, error) {
	inv, err := pluginstate.ListInstalled(cfg)
	if err != nil {
		return nil, fmt.Errorf("plugins/skills domain: list installed plugins: %w", err)
	}
	out := make(map[string]struct{})
	if plugins, ok := inv["plugins"].([]plugin.PluginInfo); ok {
		for _, p := range plugins {
			out[p.Name] = struct{}{}
		}
	}
	return out, nil
}

// findStaleSkills returns enabled skills in the `skills` table that are past the
// 90-day skill-retirement floor (staleSkillRetirementDays): used-then-cold, or
// never used and installed that long ago (staleness uses last_used_at, falling
// back to created_at when never used, so a freshly-installed skill is never
// flagged). Never-used skills carry a distinct reason. Learning.StaleProceduralDays
// <= 0 is the operator escape hatch that disables staleness detection entirely.
func (d pluginsSkillsDomain) findStaleSkills(ctx context.Context) ([]SkillFinding, error) {
	if d.store == nil || d.cfg == nil {
		return nil, nil
	}
	// StaleProceduralDays <= 0 is the operator's escape hatch to disable staleness
	// detection entirely; when enabled, skill retirement uses its own 90-day floor,
	// not the (shorter) procedural-memory sweep window.
	if d.cfg.Learning.StaleProceduralDays <= 0 {
		return nil, nil
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -staleSkillRetirementDays).Format(skillTimeLayout)

	rows, err := d.store.QueryContext(ctx,
		`SELECT id, name, COALESCE(last_used_at, '')
		   FROM skills
		  WHERE enabled = 1
		    AND COALESCE(last_used_at, created_at) < ?
		  ORDER BY name`, cutoff)
	if err != nil {
		return nil, fmt.Errorf("plugins/skills domain: query stale skills: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []SkillFinding
	for rows.Next() {
		var id, name, lastUsed string
		if err := rows.Scan(&id, &name, &lastUsed); err != nil {
			return nil, fmt.Errorf("plugins/skills domain: scan stale skill: %w", err)
		}
		// Distinguish "used then went cold" from "never triggered": the latter is
		// not abandoned in the same sense, so the operator sees an honest reason.
		reason := fmt.Sprintf("not used in >%d day(s)", staleSkillRetirementDays)
		if lastUsed == "" {
			reason = fmt.Sprintf("never used (installed >%d day(s) ago)", staleSkillRetirementDays)
		}
		out = append(out, SkillFinding{
			ID:       id,
			Name:     name,
			LastUsed: lastUsed,
			Reason:   reason,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("plugins/skills domain: iterate stale skills: %w", err)
	}
	return out, nil
}

// findDeadLearnedSkills returns learned_skills rows that are DEAD by priority:
// still active (memory_state='active', i.e. recallable) but with priority below
// Learning.DeadSkillPriorityThreshold. The session governor demotes a skill's
// priority on repeated failure, so a sub-threshold-but-still-active row is a
// procedure the agent kept attempting and that kept underperforming — a
// retirement candidate. The predicate is strictly-below (a skill exactly at the
// threshold survives). A non-positive threshold disables detection entirely
// (mirrors findStaleSkills), which is the configured default.
func (d pluginsSkillsDomain) findDeadLearnedSkills(ctx context.Context) ([]LearnedSkillFinding, error) {
	if d.store == nil || d.cfg == nil {
		return nil, nil
	}
	threshold := d.cfg.Learning.DeadSkillPriorityThreshold
	if threshold <= 0 {
		return nil, nil
	}

	rows, err := d.store.QueryContext(ctx,
		`SELECT id, name, priority
		   FROM learned_skills
		  WHERE memory_state = ?
		    AND priority < ?
		  ORDER BY priority, name`, learnedSkillActiveState, threshold)
	if err != nil {
		return nil, fmt.Errorf("plugins/skills domain: query dead learned skills: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []LearnedSkillFinding
	for rows.Next() {
		var id, name string
		var priority int
		if err := rows.Scan(&id, &name, &priority); err != nil {
			return nil, fmt.Errorf("plugins/skills domain: scan dead learned skill: %w", err)
		}
		out = append(out, LearnedSkillFinding{
			ID:       id,
			Name:     name,
			Priority: priority,
			Reason:   fmt.Sprintf("priority %d below dead threshold %d", priority, threshold),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("plugins/skills domain: iterate dead learned skills: %w", err)
	}
	return out, nil
}

// reconcile applies the proposed actions reversibly. It quarantines each dead
// plugin dir (MOVE, never delete), disables each stale catalog skill
// (enabled=0), and soft-retires each dead-by-priority learned skill
// (memory_state='pruned').
//
// Per-item resilience: every item is applied INDEPENDENTLY. A single item's
// failure (a transient SQLITE_BUSY, a filesystem error, a contended row) is
// recorded in the returned failed slice with its reason and the batch CONTINUES
// — one bad item never aborts the remaining proposals (the v1.5.1 defect where a
// single skill-retire SQLITE_BUSY killed a 44-proposal run). It stays fail-loud:
// when any item failed, the returned error summarizes the partial failure so the
// caller surfaces a non-success while still reporting every per-item outcome.
func (d pluginsSkillsDomain) reconcile(ctx context.Context, deadPlugins []PluginFinding, staleSkills []SkillFinding, deadLearned []LearnedSkillFinding) (applied, failed []Action, reconciledPlugins []PluginFinding, retiredSkills []SkillFinding, retiredLearned []LearnedSkillFinding, err error) {
	if len(deadPlugins) > 0 {
		dir := strings.TrimSpace(d.cfg.Plugins.Dir)
		quarantineDir := filepath.Join(dir, pluginQuarantineSubdir)
		// A failed quarantine-dir creation blocks every plugin move but must not
		// abort the DB reconciliation below: record each plugin as failed, then
		// fall through to the skills.
		if mkErr := os.MkdirAll(quarantineDir, 0o700); mkErr != nil {
			for _, p := range deadPlugins {
				failed = append(failed, Action{
					Summary: fmt.Sprintf("plugin %s: quarantine skipped (destination unavailable)", p.Name),
					Error:   fmt.Sprintf("create plugin quarantine %q: %v", quarantineDir, mkErr),
				})
			}
		} else {
			for _, p := range deadPlugins {
				dst := filepath.Join(quarantineDir, p.Name)
				if renErr := os.Rename(p.Dir, dst); renErr != nil {
					failed = append(failed, Action{
						Summary: fmt.Sprintf("plugin %s: quarantine failed", p.Name),
						Error:   fmt.Sprintf("quarantine plugin %q: %v", p.Name, renErr),
					})
					continue
				}
				applied = append(applied, Action{
					Summary:  fmt.Sprintf("plugin %s: unloadable install moved to quarantine", p.Name),
					Reversal: "restore from " + dst,
				})
				reconciledPlugins = append(reconciledPlugins, p)
			}
		}
	}

	for _, s := range staleSkills {
		// ExecContextRetry (not ExecContext): the mechanic writes state.db DIRECTLY
		// and must tolerate the daemon holding the WAL writer — busy_timeout plus a
		// bounded retry absorb the wait, with no daemon dependency. A still-busy item
		// falls through to the per-item failed path below rather than aborting.
		if _, execErr := d.store.ExecContextRetry(ctx,
			`UPDATE skills SET enabled = 0 WHERE id = ?`, s.ID); execErr != nil {
			failed = append(failed, Action{
				Summary: fmt.Sprintf("skill %s: retire failed", s.Name),
				Error:   fmt.Sprintf("retire skill %q: %v", s.Name, execErr),
			})
			continue
		}
		applied = append(applied, Action{
			Summary:  fmt.Sprintf("skill %s: retired (enabled=0; %s)", s.Name, s.Reason),
			Reversal: fmt.Sprintf("re-enable: UPDATE skills SET enabled = 1 WHERE id = %q", s.ID),
		})
		retiredSkills = append(retiredSkills, s)
	}

	// Per-item (not set-based) prune: a set-based UPDATE would make one contended
	// row fail the whole batch, which is exactly the abort behavior this path is
	// fixing. The DB-contention batching guidance is superseded here by the per-
	// item resilience requirement — and the apply now runs on the single daemon
	// writer, so per-row writes no longer contend across processes.
	for _, ls := range deadLearned {
		if _, execErr := d.store.ExecContextRetry(ctx,
			`UPDATE learned_skills SET memory_state = ?
			  WHERE memory_state = ? AND id = ?`,
			learnedSkillPrunedState, learnedSkillActiveState, ls.ID); execErr != nil {
			failed = append(failed, Action{
				Summary: fmt.Sprintf("learned skill %s: retire failed", ls.Name),
				Error:   fmt.Sprintf("prune dead learned skill %q: %v", ls.Name, execErr),
			})
			continue
		}
		applied = append(applied, Action{
			Summary: fmt.Sprintf("learned skill %s: retired (memory_state=%s; %s)",
				ls.Name, learnedSkillPrunedState, ls.Reason),
			Reversal: fmt.Sprintf("re-activate: UPDATE learned_skills SET memory_state = %q WHERE id = %q",
				learnedSkillActiveState, ls.ID),
		})
		retiredLearned = append(retiredLearned, ls)
	}

	if len(failed) > 0 {
		err = fmt.Errorf("plugins/skills domain: %d item(s) failed to apply; %d applied", len(failed), len(applied))
	}
	return applied, failed, reconciledPlugins, retiredSkills, retiredLearned, err
}

// proposePluginsSkills renders dead plugins + stale catalog skills + dead-by-
// priority learned skills as propose Actions.
func proposePluginsSkills(deadPlugins []PluginFinding, staleSkills []SkillFinding, deadLearned []LearnedSkillFinding) []Action {
	out := make([]Action, 0, len(deadPlugins)+len(staleSkills)+len(deadLearned))
	for _, p := range deadPlugins {
		out = append(out, Action{
			Key:      pluginKey(p.Name),
			Summary:  fmt.Sprintf("plugin %s: installed but not loadable (orphaned in %s)", p.Name, p.Dir),
			Reversal: "decline the proposal; nothing is moved until confirmed",
		})
	}
	for _, s := range staleSkills {
		out = append(out, Action{
			Key:      skillKey(s.ID),
			Summary:  fmt.Sprintf("skill %s: %s; propose retire (enabled=0)", s.Name, s.Reason),
			Reversal: "decline the proposal; nothing is disabled until confirmed",
		})
	}
	for _, ls := range deadLearned {
		out = append(out, Action{
			Key: learnedSkillKey(ls.ID),
			Summary: fmt.Sprintf("learned skill %s: dead (%s); propose retire (memory_state=%s)",
				ls.Name, ls.Reason, learnedSkillPrunedState),
			Reversal: "decline the proposal; nothing is retired until confirmed",
		})
	}
	return out
}
