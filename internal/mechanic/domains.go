package mechanic

import (
	"context"
	"fmt"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// DomainDatabase and DomainConfig are the stable domain names used by the
// Options.Domains filter, the report, and every caller. Centralized so the CLI,
// heartbeat, and agent tool cannot drift on a literal.
const (
	DomainDatabase      = "database"
	DomainConfig        = "config"
	DomainWorkspace     = "workspace"
	DomainPluginsSkills = "plugins-skills"
	DomainSecurity      = "security"
	DomainDisk          = "disk"
)

// ReportableDomains returns the propose-only domain names — everything
// `mechanic repair` can propose and `mechanic check` reports read-only. The
// auto-apply database domain is deliberately excluded: RunMechanic always applies
// a TierAutoApply domain, so a read-only check must never run it. Co-located with
// the domain definitions so a future propose-only domain is added in one place and
// automatically flows into check.
func ReportableDomains() []string {
	return []string{
		DomainConfig,
		DomainWorkspace,
		DomainPluginsSkills,
		DomainSecurity,
		DomainAutonomic,
		DomainModelFit,
		DomainToolBloat,
		DomainDisk,
		DomainScratchpad,
		DomainScratchpadDrift,
		DomainCapability,
		DomainWiring,
		DomainLoops,
	}
}

// databaseDomain is the TierAutoApply repair domain wrapping the existing
// consolidated database-repair pass (RunDatabaseRepair). It is low-risk and
// idempotent — maintenance + hygiene + dead-letter summary + integrity recheck
// against the store's own connection — so it applies on the heartbeat with no
// confirmation. Behavior is identical to calling RunDatabaseRepair directly; the
// domain only wraps it and summarizes the result into Applied actions.
type databaseDomain struct {
	store *db.Store
	opts  RepairOptions
}

func (d databaseDomain) Name() string   { return DomainDatabase }
func (d databaseDomain) Tier() RiskTier { return TierAutoApply }

// Repair runs the shared database-repair pass. apply is ignored: an auto-apply
// domain always applies (the runner asserts apply=true for this tier).
func (d databaseDomain) Repair(ctx context.Context, _ bool) (DomainReport, error) {
	report := DomainReport{Domain: d.Name(), Tier: d.Tier()}
	rep, err := RunDatabaseRepair(ctx, d.store, d.opts)
	if err != nil {
		report.Err = err
		return report, err
	}
	report.Detail = rep
	report.Applied = databaseActions(rep)
	return report, nil
}

// databaseActions summarizes a RepairReport into the unified Action list. The
// database repair is the auto-applied work, so every step is an Applied action
// with a reversal note (Rule 14). The reversal for hygiene/maintenance is the
// nightly database snapshot — the same backup the maintenance loop already
// keeps — since these are in-place SQLite mutations.
func databaseActions(rep RepairReport) []Action {
	const reversal = "restore from the most recent database snapshot (backups/)"
	m := rep.Maintenance
	actions := []Action{{
		Summary: fmt.Sprintf("database maintenance: fts_rebuilt=%v leases_cleared=%d vacuumed=%v (%.2f MB), integrity=%s",
			m.FTSRebuilt, m.LeasesCleared, m.Vacuumed, m.SizeMB, rep.IntegrityRecheck),
		Reversal: reversal,
	}}

	h := rep.Hygiene
	staled := h.StaledMemories + h.VolatileToolEventStaled
	quarantined := h.QuarantinedRows + h.VolatileToolEventQuarantined
	actions = append(actions, Action{
		Summary: fmt.Sprintf("state hygiene: staled=%d quarantined=%d derived_pruned=%d schema_reconciled=%d",
			staled, quarantined,
			h.InactiveIndexRows+h.InactiveFTSRows+h.InactiveEmbeddingRows,
			h.SchemaTablesRegistered+h.SchemaRowCountsFixed+h.SchemaStaleEntries),
		Reversal: reversal,
	})
	return actions
}

// configDomain is the TierProposeOnly repair domain wrapping the existing
// prompt-first config heal (core.ProposedConfigRepairs / core.ApplyConfigRepairs).
// It is sensitive: it rewrites the operator's persisted TOML, so it NEVER
// auto-applies. apply=false populates Proposed only (pure detection, no write);
// apply=true rewrites (backup + heal) and is invoked by the runner only after
// operator confirmation. Behavior is identical to today's config-repair flow.
type configDomain struct {
	path string
}

func (d configDomain) Name() string   { return DomainConfig }
func (d configDomain) Tier() RiskTier { return TierProposeOnly }

func (d configDomain) Repair(_ context.Context, apply bool) (DomainReport, error) {
	report := DomainReport{Domain: d.Name(), Tier: d.Tier()}

	// Dead provider/model references are REPORT-ONLY in both modes: a ref can
	// become live once the operator adds the missing provider/credential, so the
	// mechanic never auto-removes it. It is surfaced as a manual proposal here and
	// is deliberately NOT part of the auto-applied heal set.
	deadRefs, err := core.DeadModelReferences(d.path)
	if err != nil {
		report.Err = err
		return report, err
	}
	providerDrift, err := core.ProviderConfigDrift(d.path)
	if err != nil {
		report.Err = err
		return report, err
	}

	if !apply {
		repairs, err := core.ProposedConfigRepairs(d.path)
		if err != nil {
			report.Err = err
			return report, err
		}
		unsupported, _, uerr := core.CommentOutUnsupportedKeys(d.path, false)
		if uerr != nil {
			report.Err = uerr
			return report, uerr
		}
		report.Detail = ConfigProposeResult{Repairs: repairs, DeadRefs: deadRefs, UnsupportedKeys: unsupported, ProviderDrift: providerDrift}
		report.Proposed = append(configActions(repairs, false), deadRefActions(deadRefs)...)
		report.Proposed = append(report.Proposed, unsupportedKeyActions(unsupported)...)
		report.Proposed = append(report.Proposed, providerDriftActions(providerDrift)...)
		return report, nil
	}

	// apply=true reaches here ONLY after the runner has verified operator
	// confirmation. ApplyConfigRepairs(confirmed=true) backs up then rewrites the
	// healable fields; dead refs are never applied, only re-surfaced as proposals.
	applied, backupPath, err := core.ApplyConfigRepairs(d.path, true)
	if err != nil {
		report.Err = err
		return report, err
	}
	// Unsupported keys are COMMENTED OUT rather than deleted, on the same confirmed-apply pass.
	// Their own backup + atomic write + re-parse + re-validate live in core; a commenting bug
	// restores from backup rather than leaving a config that does not load.
	commented, commentBackup, cerr := core.CommentOutUnsupportedKeys(d.path, true)
	if cerr != nil {
		report.Err = cerr
		return report, cerr
	}
	if commentBackup != "" {
		backupPath = commentBackup
	}

	report.Detail = ConfigApplyResult{
		Repairs: applied, BackupPath: backupPath, DeadRefs: deadRefs, UnsupportedKeys: commented, ProviderDrift: providerDrift,
	}
	report.Applied = configActions(applied, true, backupPath)
	report.Applied = append(report.Applied, commentedKeyActions(commented)...)
	report.Proposed = append(deadRefActions(deadRefs), providerDriftActions(providerDrift)...)
	return report, nil
}

// unsupportedKeyActions renders unsupported keys as proposals: what each one does now, and what the
// repair will do to it. Both texts come from core's classification, so neither can claim an effect
// the loader does not have.
func unsupportedKeyActions(keys []core.UnsupportedKey) []Action {
	out := make([]Action, 0, len(keys))
	for _, u := range keys {
		out = append(out, Action{
			Key:      "config-unsupported:" + u.Key,
			Summary:  u.Found() + "; " + u.Plan(),
			Reversal: "commented out, not deleted: the line and its value stay in the file behind a #",
		})
	}
	return out
}

// commentedKeyActions renders what the confirmed apply actually did to each key.
func commentedKeyActions(keys []core.UnsupportedKey) []Action {
	out := make([]Action, 0, len(keys))
	for _, u := range keys {
		out = append(out, Action{
			Summary:  u.Done(),
			Reversal: "remove the leading # to restore the line",
		})
	}
	return out
}

// ConfigProposeResult is the typed Detail of a config domain PROPOSE: the
// healable repairs plus the report-only dead model references.
type ConfigProposeResult struct {
	Repairs  []core.ConfigRepair `json:"repairs"`
	DeadRefs []core.DeadModelRef `json:"dead_refs,omitempty"`
	// UnsupportedKeys are set in the file but readable by no struct field (KOP-91 (#324)), each with
	// what it actually does: most have no effect, a deprecated key may still be carried.
	UnsupportedKeys []core.UnsupportedKey       `json:"unsupported_keys,omitempty"`
	ProviderDrift   []core.ProviderDriftFinding `json:"provider_drift,omitempty"`
}

func providerDriftActions(findings []core.ProviderDriftFinding) []Action {
	out := make([]Action, 0, len(findings))
	for _, f := range findings {
		out = append(out, Action{
			Summary: fmt.Sprintf("providers.%s.%s drifted from bundled default (current=%s, bundled=%s): %s",
				f.Provider, f.Field, quote(f.Current), quote(f.Bundled), f.Reason),
			Reversal: "the mechanic reports provider config drift without auto-reverting user overrides",
			Remediation: fmt.Sprintf("update [providers.%s].%s to %s (or remove the override to inherit the bundled default), then verify with `roboticus models check --live`",
				f.Provider, f.Field, f.Bundled),
		})
	}
	return out
}

// deadRefActions renders dead model references as report-only Proposed actions,
// each carrying the EXACT operator steps to resolve it. The mechanic deliberately
// does NOT auto-edit a model reference: a "dead" ref becomes live the moment the
// operator adds the missing provider (or re-enables the bundled chat host), so
// silently removing it would discard their intent. Instead of dead-ending on
// "needs your action", it hands over the precise next step so the finding is
// actionable (charter: conclude -> recommend -> ACT).
func deadRefActions(refs []core.DeadModelRef) []Action {
	out := make([]Action, 0, len(refs))
	for _, r := range refs {
		out = append(out, Action{
			Summary:     fmt.Sprintf("%s references dead provider: %s (%s)", r.Field, quote(r.Reference), r.Reason),
			Reversal:    "the mechanic does not edit model references automatically",
			Remediation: deadRefRemediation(r),
		})
	}
	return out
}

// deadRefRemediation returns the exact steps to resolve a dead model reference:
// repoint it to a configured provider, add the missing provider, or (for the
// bundled chat host) re-enable the local host that provides it.
func deadRefRemediation(r core.DeadModelRef) string {
	if r.Provider == llm.BundledRuntimeName {
		return "re-enable the bundled chat host that serves this route: `roboticus config set models.local_chat_host.enable true` (or repoint " + r.Field + " to a configured provider)"
	}
	return fmt.Sprintf("repoint %s to a configured provider (e.g. `roboticus config set %s <provider>/<model>`), or add the missing [providers.%s] entry so the reference resolves", r.Field, r.Field, r.Provider)
}

// ConfigApplyResult is the typed Detail of a config domain APPLY: the repairs
// that were written plus the backup path of the original TOML, so callers can
// render the same "backed up to <path>" output the dedicated CLI flow produced.
type ConfigApplyResult struct {
	Repairs    []core.ConfigRepair `json:"repairs"`
	BackupPath string              `json:"backup_path"`
	DeadRefs   []core.DeadModelRef `json:"dead_refs,omitempty"`
	// UnsupportedKeys are the keys this pass COMMENTED OUT, each with what it did before. A carried
	// deprecated key had its value written to its replacement first.
	UnsupportedKeys []core.UnsupportedKey       `json:"unsupported_keys,omitempty"`
	ProviderDrift   []core.ProviderDriftFinding `json:"provider_drift,omitempty"`
}

// configRepairsKey is the SINGLE Selection key shared by every config repair. The
// config heal (core.ApplyConfigRepairs) rewrites the healable fields atomically —
// applying a subset would leave a half-healed TOML — so config is accepted or
// declined as a whole, not per field. One shared key gives the operator exactly
// that all-or-nothing choice through the same per-item confirm surface.
const configRepairsKey = "config:repairs"

// configActions renders config repairs as unified Actions. Applied actions carry
// the backup path as their reversal (restore the .bak); proposals describe the
// would-be apply as the reversal path. Every repair shares configRepairsKey so the
// operator's confirm is one all-or-nothing decision for the atomic heal.
func configActions(repairs []core.ConfigRepair, applied bool, backupPath ...string) []Action {
	out := make([]Action, 0, len(repairs))
	for _, r := range repairs {
		summary := fmt.Sprintf("%s: %s -> %s", r.Field, quote(r.Current), quote(r.Proposed))
		if reason := strings.TrimSpace(r.Reason); reason != "" {
			summary += " (" + reason + ")"
		}
		reversal := "decline the proposal; nothing is written until confirmed"
		if applied {
			bak := ""
			if len(backupPath) > 0 {
				bak = strings.TrimSpace(backupPath[0])
			}
			if bak != "" {
				reversal = "restore the backed-up config: " + bak
			} else {
				reversal = "restore the previous config from backups/"
			}
		}
		out = append(out, Action{Key: configRepairsKey, Summary: summary, Reversal: reversal})
	}
	return out
}

func quote(v string) string {
	if v == "" {
		return "(empty)"
	}
	return fmt.Sprintf("%q", v)
}
