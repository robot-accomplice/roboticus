package mechanic

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/agent/memory"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

type padDistiller struct {
	findings []memory.DistilledFinding
	err      error
}

func (p padDistiller) DistillScratchpad(_ context.Context, _ []string) ([]memory.DistilledFinding, error) {
	return p.findings, p.err
}

func padDomain(t *testing.T, distiller memory.ScratchpadDistiller) (scratchpadDomain, *db.Store, context.Context) {
	t.Helper()
	store, err := db.Open(t.TempDir() + "/mech.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cfg := core.DefaultConfig()
	return scratchpadDomain{store: store, cfg: &cfg, distiller: distiller}, store, context.Background()
}

func seedSession(t *testing.T, store *db.Store, ctx context.Context, id, status string) {
	t.Helper()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES (?, 'a', 'k', ?, datetime('now'), datetime('now'))`, id, status); err != nil {
		t.Fatalf("seed session: %v", err)
	}
}

func seedPad(t *testing.T, store *db.Store, ctx context.Context, sid, tid, content, tags string) {
	t.Helper()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO working_memory (id, session_id, task_id, entry_type, content, importance, tags)
		 VALUES (?, ?, ?, 'scratchpad', ?, 6, ?)`,
		db.NewID(), sid, tid, content, tags); err != nil {
		t.Fatalf("seed pad: %v", err)
	}
}

// `mechanic check` must be genuinely READ-ONLY. A domain that quietly mutates during a check
// destroys the operator's ability to look before deciding, which is the whole point of the tier.
func TestScratchpadDomain_CheckIsReadOnly(t *testing.T) {
	d, store, ctx := padDomain(t, nil)
	seedPad(t, store, ctx, "gone-session", "t1", "orphaned state", "")

	report, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if len(report.Applied) != 0 {
		t.Errorf("a propose-only check must apply nothing, got %+v", report.Applied)
	}
	if len(report.Proposed) == 0 {
		t.Error("the orphaned pad must be surfaced as a proposal")
	}
	var live int
	_ = store.QueryRowContext(ctx, `SELECT COUNT(*) FROM working_memory`).Scan(&live)
	if live != 1 {
		t.Errorf("check mutated state: %d live pads remain, want 1", live)
	}
}

// Ad-hoc ANALYSIS is the domain's first job: an operator running a check gets the state picture
// whether or not anything needs repairing. Each count names a distinct stuck condition, so a
// single aggregate would tell the operator something is wrong without telling them what.
func TestScratchpadDomain_AnalysisDistinguishesEachStuckCondition(t *testing.T) {
	d, store, ctx := padDomain(t, nil)
	seedSession(t, store, ctx, "live", "active")
	seedSession(t, store, ctx, "dead", "expired")

	seedPad(t, store, ctx, "live", "t-live", "in progress", `["plan"]`)
	seedPad(t, store, ctx, "dead", "t-dead", "should have been archived", "")
	seedPad(t, store, ctx, "vanished", "t-orphan", "session row is gone", "")
	seedPad(t, store, ctx, "live", "t-bad", "unqueryable", `{not json`)

	a, err := d.analyze(ctx)
	if err != nil {
		t.Fatalf("analyze: %v", err)
	}
	if a.LivePads != 4 {
		t.Errorf("LivePads = %d, want 4", a.LivePads)
	}
	if a.OrphanedLivePads != 1 {
		t.Errorf("OrphanedLivePads = %d, want 1 (the session row is gone, so it can never expire)", a.OrphanedLivePads)
	}
	if a.StrandedLivePads != 1 {
		t.Errorf("StrandedLivePads = %d, want 1 (expired session, never archived)", a.StrandedLivePads)
	}
	if a.MalformedTagPads != 1 {
		t.Errorf("MalformedTagPads = %d, want 1 (unparseable marks make a pad unqueryable)", a.MalformedTagPads)
	}
	if a.ArchiveRetentionDay != core.DefaultScratchpadArchiveRetentionDays {
		t.Errorf("the window in force must be reported, got %d", a.ArchiveRetentionDay)
	}
}

// An orphaned pad is the nastiest of the stuck states: its session row is gone, so the expiry
// sweep (which JOINs sessions) can never reach it. It is simultaneously unreachable and immortal.
// The repair must ARCHIVE it, not delete it: it may be the only surviving record of that run.
func TestScratchpadDomain_RepairsOrphanedPadsByArchivingNotDeleting(t *testing.T) {
	d, store, ctx := padDomain(t, nil)
	seedPad(t, store, ctx, "vanished", "t-orphan", "the only record of that run", "")

	report, err := d.RepairSelected(ctx, Selection{"scratchpad:orphaned-live-pads": true})
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	if len(report.Applied) == 0 {
		t.Fatalf("nothing applied: %+v", report)
	}
	var live int
	_ = store.QueryRowContext(ctx, `SELECT COUNT(*) FROM working_memory WHERE entry_type = 'scratchpad'`).Scan(&live)
	if live != 0 {
		t.Errorf("the orphaned pad is still live (%d)", live)
	}
	var archivedContent string
	if err := store.QueryRowContext(ctx,
		`SELECT content FROM scratchpad_archive`).Scan(&archivedContent); err != nil {
		t.Fatalf("the orphaned pad was DESTROYED rather than archived: %v", err)
	}
	if !strings.Contains(archivedContent, "only record") {
		t.Errorf("archived content = %q", archivedContent)
	}
}

// Subset apply: the operator accepts some findings and declines others. A domain that applied
// everything once any item was accepted would make the per-item choice a lie.
func TestScratchpadDomain_AppliesOnlyAcceptedFindings(t *testing.T) {
	d, store, ctx := padDomain(t, nil)
	seedSession(t, store, ctx, "dead", "expired")
	seedPad(t, store, ctx, "vanished", "t-orphan", "orphaned", "")
	seedPad(t, store, ctx, "dead", "t-stranded", "stranded", "")

	// Accept ONLY the orphan repair.
	if _, err := d.RepairSelected(ctx, Selection{"scratchpad:orphaned-live-pads": true}); err != nil {
		t.Fatalf("repair: %v", err)
	}
	var stranded int
	_ = store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM working_memory WHERE entry_type = 'scratchpad' AND session_id = 'dead'`).Scan(&stranded)
	if stranded != 1 {
		t.Errorf("the DECLINED stranded-pad repair was applied anyway (%d pads left, want 1)", stranded)
	}
}

// Without a distiller the backlog must still be VISIBLE, carrying the remediation. An unserviced
// backlog is deleted unread when the retention window comes round, and a backlog nobody can see is
// exactly how that happens quietly.
func TestScratchpadDomain_UndistilledBacklogIsVisibleWithoutADistiller(t *testing.T) {
	d, store, ctx := padDomain(t, nil)
	seedPad(t, store, ctx, "s1", "t1", "a durable fact lives in here", "")
	mm := memory.NewManager(memory.Config{}, store)
	if _, err := mm.ArchiveScratchpad(ctx, "s1", "t1", "done"); err != nil {
		t.Fatal(err)
	}

	report, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	var found *Action
	for i := range report.Proposed {
		if strings.Contains(report.Proposed[i].Summary, "distil") {
			found = &report.Proposed[i]
		}
	}
	if found == nil {
		t.Fatalf("the undistilled backlog must be surfaced: %+v", report.Proposed)
	}
	if found.Remediation == "" {
		t.Error("with no distiller configured the finding must carry the remediation, not dead-end")
	}
	if found.Key != "" {
		t.Error("a finding the mechanic cannot apply itself must have no key, so it is never prompted for apply")
	}
}

// With a distiller, the confirmed apply actually routes durable value out.
func TestScratchpadDomain_DistillsTheBacklogWhenConfirmed(t *testing.T) {
	d, store, ctx := padDomain(t, padDistiller{findings: []memory.DistilledFinding{
		{Kind: memory.DistillFact, Key: "example-target.test.needs_login", Value: "the apply button requires a session"},
	}})
	seedPad(t, store, ctx, "s1", "t1", "apply button missing until logged in", "")
	mm := memory.NewManager(memory.Config{}, store)
	if _, err := mm.ArchiveScratchpad(ctx, "s1", "t1", "done"); err != nil {
		t.Fatal(err)
	}

	if _, err := d.RepairSelected(ctx, Selection{"scratchpad:undistilled-backlog": true}); err != nil {
		t.Fatalf("repair: %v", err)
	}
	var facts int
	_ = store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM semantic_memory WHERE category = 'scratchpad_distilled'`).Scan(&facts)
	if facts != 1 {
		t.Errorf("the distillation did not route the fact into semantic memory (%d rows)", facts)
	}
	var state string
	_ = store.QueryRowContext(ctx, `SELECT state FROM scratchpad_archive`).Scan(&state)
	if state != memory.ScratchpadDistilled {
		t.Errorf("pad state = %q, want distilled", state)
	}
}

// A single pad's extraction failure must not strand the rest of the backlog, but it must be
// RECORDED. A failure that is neither fatal nor visible is how a backlog silently stops draining.
func TestScratchpadDomain_ADistillationFailureIsRecordedNotSwallowed(t *testing.T) {
	d, store, ctx := padDomain(t, padDistiller{err: errContext})
	seedPad(t, store, ctx, "s1", "t1", "content", "")
	mm := memory.NewManager(memory.Config{}, store)
	if _, err := mm.ArchiveScratchpad(ctx, "s1", "t1", "done"); err != nil {
		t.Fatal(err)
	}

	report, err := d.RepairSelected(ctx, Selection{"scratchpad:undistilled-backlog": true})
	if err != nil {
		t.Fatalf("the pass must complete despite a per-item failure: %v", err)
	}
	if len(report.Failed) != 1 || report.Failed[0].Error == "" {
		t.Fatalf("the failure must be recorded with its cause: %+v", report.Failed)
	}
	if report.Err == nil {
		t.Error("a pass with failed repairs must stay fail-loud at the domain level")
	}
}

var errContext = &distillErr{}

type distillErr struct{}

func (e *distillErr) Error() string { return "provider unavailable" }

// Registration proof: a domain that exists but is never selected is a seam that does nothing.
// It must be in ReportableDomains (so `mechanic check` runs it) AND selected by the runner when
// its dependencies are present.
func TestScratchpadDomain_IsReachableFromCheckAndTheRunner(t *testing.T) {
	var inReportable bool
	for _, name := range ReportableDomains() {
		if name == DomainScratchpad {
			inReportable = true
		}
	}
	if !inReportable {
		t.Error("the scratchpad domain must be in ReportableDomains or `mechanic check` never runs it")
	}

	store, err := db.Open(t.TempDir() + "/sel.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	cfg := core.DefaultConfig()

	var selected bool
	for _, d := range selectDomains(Deps{Store: store, Config: &cfg}, nil) {
		if d.Name() == DomainScratchpad {
			selected = true
			if _, ok := d.(selectiveRepairer); !ok {
				t.Error("the domain must support subset apply, or the operator's per-item accept/decline is all-or-nothing")
			}
		}
	}
	if !selected {
		t.Error("the runner must select the scratchpad domain when a store and config are present")
	}
}

// ArchivedPads must be the TOTAL archive size (KOP-117 (#351)). It was byte-identical SQL to
// UndistilledBacklog -- same query, same bound constant -- so the two fields were always equal and
// archived_pads could not report the thing its name implies. Sitting next to distilled_pads, an
// operator computing archived_pads - distilled_pads, or watching archive growth, got a wrong answer.
//
// The assertion that would have caught it: distilling a pad must move it from the undistilled
// backlog WITHOUT changing the archive total.
func TestScratchpadDomain_ArchivedPadsIsTheTotalNotTheUndistilledBacklog(t *testing.T) {
	d, store, ctx := padDomain(t, nil)
	seedSession(t, store, ctx, "s1", "expired")
	for _, state := range []string{memory.ScratchpadArchived, memory.ScratchpadArchived, memory.ScratchpadDistilled} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO scratchpad_archive (id, session_id, task_id, content, state, created_at, archived_at)
			 VALUES (?, 's1', 't1', 'body', ?, datetime('now'), datetime('now'))`,
			db.NewID(), state); err != nil {
			t.Fatalf("seed archive: %v", err)
		}
	}

	a, err := d.analyze(ctx)
	if err != nil {
		t.Fatalf("analyze: %v", err)
	}
	if a.ArchivedPads != 3 {
		t.Errorf("ArchivedPads = %d, want 3 (the TOTAL archive, distilled or not)", a.ArchivedPads)
	}
	if a.DistilledPads != 1 {
		t.Errorf("DistilledPads = %d, want 1", a.DistilledPads)
	}
	if a.UndistilledBacklog != 2 {
		t.Errorf("UndistilledBacklog = %d, want 2", a.UndistilledBacklog)
	}
	if a.ArchivedPads == a.UndistilledBacklog {
		t.Error("ArchivedPads and UndistilledBacklog are equal: two names reporting one number, which is what made archived_pads unreadable")
	}
}
