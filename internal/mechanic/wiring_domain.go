// wiring_domain.go — Mechanic WIRING domain: features that are ON but have never actually run.
//
// This closes the mechanic's blind spot over the framework's own wiring, and it targets ONE
// recurring defect class: configured-but-functionally-inert. A knob reads true, the config
// validates, the soak passes, the dashboard is green -- and the feature has never executed once.
//
// It keeps happening because nothing looks for it. agent.autonomy_max_react_turns was validated,
// documented, and read by NOTHING for its entire life; an operator who set it saw no effect and had
// no way to discover that. A channel enabled with a bad token fails only when a message arrives. An
// approval gate naming a tool that does not exist reads as protection while gating nothing.
//
// The detector is deliberately grounded in RECORDED STATE rather than in reachability analysis:
// "the config says this is on, and the durable evidence it would leave behind does not exist".
// That is falsifiable from the database, which is the standard a diagnosis has to meet.
//
// Two guards keep it from crying wolf, because a noisy detector gets ignored and an ignored
// detector is the same as no detector:
//   - instance maturity: a fresh install has run nothing yet, so nothing is reported until the
//     instance has enough recorded activity for absence to MEAN something.
//   - per-check anchors: each check names the exact table its evidence lives in, so a finding is
//     always reproducible by hand rather than inferred.

package mechanic

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/schedule"
)

// DomainWiring is the stable domain name.
const DomainWiring = "wiring"

// wiringMaturityTurns is how much recorded activity an instance needs before "this never ran" is
// evidence rather than a statement about the install being new. Below it the domain reports
// nothing: a first-boot instance where every subsystem is legitimately unexercised would otherwise
// produce a wall of findings, and a domain that is wrong on day one is a domain nobody reads.
const wiringMaturityTurns = 50

// inertCheck is one configured-but-never-exercised probe. Each pairs a config predicate with the
// durable evidence that feature leaves behind, so a finding is always "config says yes, table says
// never" rather than a guess about reachability.
type inertCheck struct {
	feature  string                  // operator-facing name
	setting  string                  // the config knob that turned it on
	enabled  func(*core.Config) bool // is it configured ON
	evidence string                  // the table its activity lands in
	where    string                  // optional predicate narrowing the evidence to this feature
	args     []any                   // predicate args
	meaning  string                  // what the absence of evidence MEANS for the operator
}

// inertChecks are the probes. Every entry names a real config field and a real table; a check whose
// evidence table does not exist would report every instance as broken, so the pairing is the part
// that has to be right.
var inertChecks = []inertCheck{
	{
		feature:  "agency (proactive work discovery)",
		setting:  "agency.enabled",
		enabled:  func(c *core.Config) bool { return c.Agency.Enabled },
		evidence: "agency_decisions",
		meaning:  "the agency loop has never recorded a single decision, so proactive work discovery is on but has never run",
	},
	{
		feature:  "managed browser (web actuation)",
		setting:  "browser.enabled",
		enabled:  func(c *core.Config) bool { return c.Browser.Enabled },
		evidence: "actuation_ledger",
		meaning:  "the browser runtime is on but has never completed a single actuation, so web tasks are silently unavailable",
	},
	{
		feature:  "knowledge ingestion",
		setting:  "knowledge.enabled",
		enabled:  func(c *core.Config) bool { return c.Knowledge.Enabled },
		evidence: "knowledge_facts",
		meaning:  "knowledge ingestion is on but has never produced a fact, so the source is configured and unread",
	},
	{
		feature:  "pattern learning",
		setting:  "learning.enabled",
		enabled:  func(c *core.Config) bool { return c.Learning.Enabled },
		evidence: "learned_skills",
		meaning:  "pattern learning is on but has never learned a skill, so the loop is running without ever converging",
	},
	{
		feature:  "heartbeat survival check",
		setting:  "heartbeat.interval_seconds (survival_check)",
		enabled:  func(c *core.Config) bool { return c.Heartbeat.IntervalSeconds > 0 },
		evidence: "heartbeat_task_results",
		where:    "task_name = ?",
		args:     []any{string(schedule.TaskSurvivalCheck)},
		meaning:  "the heartbeat interval is set but survival_check has never recorded a result",
	},
	{
		feature: "heartbeat memory curation",
		setting: "heartbeat.memory_interval_seconds (memory_prune)",
		enabled: func(c *core.Config) bool {
			return c.Heartbeat.MemoryIntervalSeconds > 0 || c.Heartbeat.IntervalSeconds > 0
		},
		evidence: "heartbeat_task_results",
		where:    "task_name = ?",
		args:     []any{string(schedule.TaskMemoryPrune)},
		meaning:  "the memory heartbeat is enabled but memory_prune has never recorded a result",
	},
	{
		feature: "heartbeat cache maintenance",
		setting: "heartbeat.maintenance_interval_seconds (cache_evict)",
		enabled: func(c *core.Config) bool {
			return c.Heartbeat.MaintenanceIntervalSeconds > 0 || c.Heartbeat.IntervalSeconds > 0
		},
		evidence: "heartbeat_task_results",
		where:    "task_name = ?",
		args:     []any{string(schedule.TaskCacheEvict)},
		meaning:  "the maintenance heartbeat is enabled but cache_evict has never recorded a result",
	},
	{
		feature: "multi-instance A2A peer teaming",
		setting: "a2a.peers",
		enabled: func(c *core.Config) bool {
			return c.A2A.Enabled && len(c.A2A.Peers) > 0
		},
		evidence: "peer_interaction_receipts",
		meaning:  "A2A peers are configured but no peer interaction receipt has ever been recorded",
	},
}

// wiringDomain detects configured-but-inert features.
type wiringDomain struct {
	store *db.Store
	cfg   *core.Config
	// toolNames is the live registered tool surface, supplied by the caller that HAS a registry.
	// Nil disables the tool-gate checks entirely rather than guessing at the tool set: a partial
	// name list would report correctly-gated tools as inert, which is worse than not checking.
	toolNames []string
}

func (d wiringDomain) Name() string   { return DomainWiring }
func (d wiringDomain) Tier() RiskTier { return TierProposeOnly }

// WiringAnalysis is the typed Detail: the state picture behind the findings.
type WiringAnalysis struct {
	InstanceTurns   int      `json:"instance_turns"`
	Mature          bool     `json:"mature"` // enough activity for "never ran" to be evidence
	InertFeatures   []string `json:"inert_features,omitempty"`
	InertToolGates  []string `json:"inert_tool_gates,omitempty"`
	ToolSurfaceSize int      `json:"tool_surface_size"`
}

func (d wiringDomain) Repair(ctx context.Context, apply bool) (DomainReport, error) {
	report := DomainReport{Domain: d.Name(), Tier: d.Tier()}
	if d.store == nil || d.cfg == nil {
		return report, nil
	}
	analysis := WiringAnalysis{ToolSurfaceSize: len(d.toolNames)}

	turns, err := recordedTurnCount(ctx, d.store)
	if err != nil {
		report.Err = fmt.Errorf("wiring domain: instance maturity probe failed: %w", err)
		return report, report.Err
	}
	analysis.InstanceTurns = turns
	analysis.Mature = analysis.InstanceTurns >= wiringMaturityTurns

	// Inert tool gates do NOT need instance maturity: a gate naming a tool that does not exist is
	// wrong the moment it is written, regardless of how much the instance has run.
	for _, finding := range d.inertToolGates() {
		analysis.InertToolGates = append(analysis.InertToolGates, finding.name)
		report.Proposed = append(report.Proposed, Action{
			// No key: the mechanic must not edit an operator's security posture on its behalf.
			// Guessing which real tool a typo meant is exactly how a gate ends up protecting the
			// wrong thing.
			Summary: fmt.Sprintf("%s names %q, which matches no registered tool: this gate protects nothing",
				finding.setting, finding.name),
			Remediation: fmt.Sprintf("correct or remove %q in %s; the registered tools are: %s",
				finding.name, finding.setting, strings.Join(d.sortedToolNames(), ", ")),
		})
	}

	if analysis.Mature {
		for _, c := range inertChecks {
			if !c.enabled(d.cfg) {
				continue
			}
			used, err := d.hasEvidence(ctx, c)
			if err != nil {
				// A missing table is a defect in the CHECK, not in the instance. Record it rather
				// than reporting the feature as inert on the strength of a broken probe.
				report.Failed = append(report.Failed, Action{
					Summary: fmt.Sprintf("probe %s (%s)", c.feature, c.evidence),
					Error:   err.Error(),
				})
				continue
			}
			if used {
				continue
			}
			analysis.InertFeatures = append(analysis.InertFeatures, c.setting)
			report.Proposed = append(report.Proposed, Action{
				Summary: fmt.Sprintf("%s is enabled (%s) but has never run: %s", c.feature, c.setting, c.meaning),
				Remediation: fmt.Sprintf("verify %s end to end, or turn it off. Evidence checked: zero rows in %s across %d recorded turns.",
					c.setting, c.evidence, analysis.InstanceTurns),
			})
		}
	}

	report.Detail = analysis
	if len(report.Failed) > 0 {
		report.Err = fmt.Errorf("wiring domain: %d probe(s) failed", len(report.Failed))
	}
	return report, nil
}

// hasEvidence reports whether a feature has ever left its durable trace.
func (d wiringDomain) hasEvidence(ctx context.Context, c inertCheck) (bool, error) {
	query := "SELECT COUNT(*) FROM " + c.evidence
	if c.where != "" {
		query += " WHERE " + c.where
	}
	var n int
	if err := d.store.QueryRowContext(ctx, query, c.args...).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

type inertGate struct{ setting, name string }

// inertToolGates finds approval-gate entries that name no registered tool.
//
// This is the security-relevant half. approvals.gated_tools and blocked_tools are matched by EXACT
// name, so a typo, a rename, or a tool that was never registered leaves the operator believing a
// dangerous capability is gated when nothing gates it. The config still validates: it is a list of
// strings, and every string is well-formed. Only the live registry can say the name means nothing.
func (d wiringDomain) inertToolGates() []inertGate {
	if len(d.toolNames) == 0 || d.cfg == nil {
		return nil
	}
	registered := make(map[string]bool, len(d.toolNames))
	for _, n := range d.toolNames {
		registered[strings.ToLower(strings.TrimSpace(n))] = true
	}
	var out []inertGate
	for _, spec := range []struct {
		setting string
		names   []string
	}{
		{"approvals.gated_tools", d.cfg.Approvals.GatedTools},
		{"approvals.blocked_tools", d.cfg.Approvals.BlockedTools},
	} {
		for _, name := range spec.names {
			clean := strings.ToLower(strings.TrimSpace(name))
			if clean == "" || registered[clean] {
				continue
			}
			out = append(out, inertGate{setting: spec.setting, name: strings.TrimSpace(name)})
		}
	}
	return out
}

func (d wiringDomain) sortedToolNames() []string {
	names := append([]string(nil), d.toolNames...)
	sort.Strings(names)
	return names
}
