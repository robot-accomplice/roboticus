package mechanic

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

func wiringFixture(t *testing.T, tools []string) (wiringDomain, *db.Store, *core.Config, context.Context) {
	t.Helper()
	store, err := db.Open(t.TempDir() + "/wiring.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cfg := core.DefaultConfig()
	return wiringDomain{store: store, cfg: &cfg, toolNames: tools}, store, &cfg, context.Background()
}

// matureInstance gives the instance enough recorded activity that "never ran" is evidence.
func matureInstance(t *testing.T, store *db.Store, ctx context.Context) {
	t.Helper()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES ('s-mature', 'a', 'k', 'active', datetime('now'), datetime('now'))`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < wiringMaturityTurns; i++ {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO turns (id, session_id, created_at) VALUES (?, 's-mature', datetime('now'))`,
			db.NewID()); err != nil {
			t.Fatal(err)
		}
	}
}

// EVERY check's evidence table must exist. A probe naming a table that is not there fails for every
// instance, which would report a healthy feature as inert -- the exact false positive that makes a
// detector worth ignoring. This is the check on the checks.
func TestWiringDomain_EveryProbeQueriesARealTable(t *testing.T) {
	d, store, cfg, ctx := wiringFixture(t, nil)
	for _, c := range inertChecks {
		if _, err := d.hasEvidence(ctx, c); err != nil {
			t.Errorf("probe %q queries %q, which does not work: %v", c.feature, c.evidence, err)
		}
		if c.setting == "" || c.meaning == "" {
			t.Errorf("probe %q must name its config knob and what the absence MEANS", c.feature)
		}
		// The predicate must actually read config, not be hardcoded.
		if c.enabled == nil {
			t.Errorf("probe %q has no enabled predicate", c.feature)
		}
	}
	_ = store
	_ = cfg
}

// A FRESH instance must report nothing. Everything is legitimately unexercised on day one, and a
// domain that produces a wall of findings on first boot is one nobody reads afterwards.
func TestWiringDomain_YoungInstanceReportsNothing(t *testing.T) {
	d, _, cfg, ctx := wiringFixture(t, nil)
	cfg.Agency.Enabled = true
	cfg.Browser.Enabled = true

	report, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	if len(report.Proposed) != 0 {
		t.Errorf("a young instance must not be reported as inert: %+v", report.Proposed)
	}
	a := report.Detail.(WiringAnalysis)
	if a.Mature {
		t.Error("an instance with no turns must not be considered mature")
	}
}

// THE defect class: a feature reads ON, the config validates, and it has never run once. This is
// what agent.autonomy_max_react_turns was for its entire life.
func TestWiringDomain_DetectsAnEnabledFeatureThatNeverRan(t *testing.T) {
	d, store, cfg, ctx := wiringFixture(t, nil)
	matureInstance(t, store, ctx)
	cfg.Agency.Enabled = true

	report, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	var found *Action
	for i := range report.Proposed {
		if strings.Contains(report.Proposed[i].Summary, "agency.enabled") {
			found = &report.Proposed[i]
		}
	}
	if found == nil {
		t.Fatalf("an enabled-but-never-run subsystem must be reported: %+v", report.Proposed)
	}
	// The finding must be reproducible by hand: name the evidence table and the sample size.
	if !strings.Contains(found.Remediation, "agency_decisions") {
		t.Errorf("the finding must name the evidence table so it can be verified by hand: %q", found.Remediation)
	}
}

// A feature that HAS run must not be reported. A detector that fires on working features trains the
// operator to ignore it.
func TestWiringDomain_SilentOnAFeatureThatHasRun(t *testing.T) {
	d, store, cfg, ctx := wiringFixture(t, nil)
	matureInstance(t, store, ctx)
	cfg.Agency.Enabled = true
	if _, err := store.ExecContext(ctx,
		`INSERT INTO agency_decisions (id, candidate_id, summary, scope, action_class, disposition, reason)
		 VALUES (?, 'cand-1', 'did some proactive work', 'memory', 'observe', 'observe_only', 'test evidence')`,
		db.NewID()); err != nil {
		t.Fatalf("seed agency evidence: %v", err)
	}
	report, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	for _, p := range report.Proposed {
		if strings.Contains(p.Summary, "agency.enabled") {
			t.Errorf("a feature with recorded activity must NOT be reported inert: %q", p.Summary)
		}
	}
}

// A disabled feature is not a finding. Off is a legitimate state, not a defect.
func TestWiringDomain_SilentOnDisabledFeatures(t *testing.T) {
	d, store, cfg, ctx := wiringFixture(t, nil)
	matureInstance(t, store, ctx)
	cfg.Agency.Enabled = false

	report, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	for _, p := range report.Proposed {
		if strings.Contains(p.Summary, "agency") {
			t.Errorf("a disabled feature must not be reported: %q", p.Summary)
		}
	}
}

// The security-relevant half: an approval gate naming a tool that does not exist reads as
// protection while gating nothing. The config validates fine -- it is a well-formed list of
// strings -- so only the live registry can reveal that the name means nothing.
func TestWiringDomain_DetectsAnApprovalGateThatProtectsNothing(t *testing.T) {
	d, _, cfg, ctx := wiringFixture(t, []string{"read_file", "write_file", "browser_click"})
	cfg.Approvals.GatedTools = []string{"write_file", "delete_everything"}
	cfg.Approvals.BlockedTools = []string{"brower_click"} // transposed: a real typo shape

	report, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	joined := ""
	for _, p := range report.Proposed {
		joined += p.Summary + "|" + p.Remediation + "\n"
	}
	if !strings.Contains(joined, "delete_everything") {
		t.Errorf("a gated tool that does not exist must be reported:\n%s", joined)
	}
	if !strings.Contains(joined, "brower_click") {
		t.Errorf("a typo'd blocked tool must be reported:\n%s", joined)
	}
	if strings.Contains(joined, "\"write_file\"") {
		t.Errorf("a CORRECTLY gated tool must not be reported:\n%s", joined)
	}
	// Never auto-apply a change to the operator's security posture: guessing which real tool a
	// typo meant is how a gate ends up protecting the wrong thing.
	for _, p := range report.Proposed {
		if strings.Contains(p.Summary, "matches no registered tool") && p.Key != "" {
			t.Error("an inert-gate finding must carry no apply key; the mechanic must not rewrite security config on its own")
		}
	}
}

// Tool-gate checks need the real registry. Without it they must be SKIPPED, not guessed: a partial
// tool list would report correctly-gated tools as inert, which is a false alarm on a security knob.
func TestWiringDomain_SkipsToolGateChecksWithoutTheRegistry(t *testing.T) {
	d, _, cfg, ctx := wiringFixture(t, nil) // no registry supplied
	cfg.Approvals.GatedTools = []string{"anything_at_all"}

	report, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	for _, p := range report.Proposed {
		if strings.Contains(p.Summary, "matches no registered tool") {
			t.Errorf("without the registry the tool set is unknown; reporting a gate as inert is a guess: %q", p.Summary)
		}
	}
}

// Inert gates are reported regardless of instance maturity: a gate naming a tool that does not
// exist is wrong the moment it is written, not after fifty turns.
func TestWiringDomain_InertGatesDoNotWaitForMaturity(t *testing.T) {
	d, _, cfg, ctx := wiringFixture(t, []string{"read_file"})
	cfg.Approvals.GatedTools = []string{"nonexistent_tool"}

	report, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	if len(report.Proposed) == 0 {
		t.Error("an inert gate must be reported on a young instance too; it is wrong on day one")
	}
}

// A sibling heartbeat task writing to heartbeat_task_results must not mask another
// declared heartbeat task that has never recorded a result of its own kind.
func TestWiringDomain_HeartbeatChecksPerKindNotMaskedBySiblings(t *testing.T) {
	d, store, cfg, ctx := wiringFixture(t, nil)
	matureInstance(t, store, ctx)
	cfg.Heartbeat.IntervalSeconds = 60

	if _, err := store.ExecContext(ctx,
		`INSERT INTO heartbeat_task_results (id, task_name, success, message)
		 VALUES (?, 'survival_check', 1, 'ok')`,
		db.NewID()); err != nil {
		t.Fatalf("seed survival_check evidence: %v", err)
	}

	report, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	var summaries []string
	for _, p := range report.Proposed {
		summaries = append(summaries, p.Summary)
	}
	joined := strings.Join(summaries, "\n")
	if strings.Contains(joined, "survival_check") {
		t.Errorf("survival_check has recorded evidence and must not be reported inert:\n%s", joined)
	}
	if !strings.Contains(joined, "memory_prune") {
		t.Errorf("memory_prune has no recorded evidence and must not be masked by survival_check:\n%s", joined)
	}
	if !strings.Contains(joined, "cache_evict") {
		t.Errorf("cache_evict has no recorded evidence and must not be masked by survival_check:\n%s", joined)
	}
}
