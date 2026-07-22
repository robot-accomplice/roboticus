package db

import (
	"context"
	"fmt"
	"sort"
	"testing"
	"time"

	"roboticus/internal/core"
)

// reclamationProbeAge is far outside every retention window, so a surviving probe row means the
// table has no working age reclaim -- not that the window merely had not elapsed.
const reclamationProbeAge = -400

// TestRetention_EveryAgeBoundedTableIsActuallyReclaimed is the enforcement half of the retention
// registry, and the reason it exists is that the registry's own enumeration test could not catch
// the outage it was written to prevent.
//
// TestRetentionRegistry_EveryTimestampedTableClassified asks "is this table CLASSIFIED?" -- a
// question about a map entry. It passes green while a table classified retentionAgeBounded with
// the reason "prune by age" is pruned by absolutely nothing. That is not hypothetical: 26 of the
// 31 age-bounded tables were in exactly that state, including session_messages, turns, and
// tool_calls -- the unbounded growth behind the 2026-06-26 1.29GB startup stall. A green
// classification test sat over the whole thing.
//
// So this test asks the only question that cannot be answered by a declaration: insert a row far
// older than any window into each age-bounded table, run the real hygiene pipeline, and check the
// row is GONE. Declarations can drift, lie, or name a function that no longer prunes; reclaimed
// bytes cannot. A table earns "prune by age" here by actually being pruned by age.
func TestRetention_EveryAgeBoundedTableIsActuallyReclaimed(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	aged := now.AddDate(0, 0, reclamationProbeAge).Format("2006-01-02 15:04:05")

	// Parent fixtures, inserted FK-order-first. The session is dormant+expired and ancient so the
	// reaper claims it, which is exactly how its cascade-owned children are reclaimed in
	// production. Each fixture is itself an age-bounded table, so each is asserted below too:
	// scaffolding does not earn an exemption.
	parents := map[string]string{}
	insReapSession(t, store, "reclaim-session", "expired", aged)
	parents["session_id"] = "reclaim-session"
	insReapTurn(t, store, "reclaim-turn", "reclaim-session", aged)
	parents["turn_id"] = "reclaim-turn"

	for _, f := range []struct{ table, id, parentCol string }{
		{"pipeline_traces", "reclaim-pipeline-trace", "pipeline_trace_id"},
		{"agent_tasks", "reclaim-agent-task", "task_id"},
	} {
		if err := insertProbeRow(ctx, store, f.table, f.id, aged, parents); err != nil {
			t.Fatalf("parent fixture %s: %v", f.table, err)
		}
		parents[f.parentCol] = f.id
	}

	// Probe every age-bounded table. The fixtures above are already inserted, so skip re-inserting
	// them -- but they stay in the assert set.
	inserted := map[string]bool{
		"sessions": true, "turns": true, "pipeline_traces": true, "agent_tasks": true,
	}
	var probed []string
	for table, class := range retentionClassification {
		if class.bucket != retentionAgeBounded {
			continue
		}
		if !inserted[table] {
			if err := insertProbeRow(ctx, store, table, "reclaim-probe-"+table, aged, parents); err != nil {
				t.Fatalf("probe fixture for %s could not be inserted -- fix the probe, do not skip the "+
					"table (skipping is how 26 tables went unpruned): %v", table, err)
			}
		}
		probed = append(probed, table)
	}
	sort.Strings(probed)

	if _, err := store.RunHygiene(ctx, RetentionPolicy{
		QuarantineDays: core.DefaultMechanicQuarantineRetentionDays,
		SessionDays:    core.DefaultSessionRetentionDays,
	}, now); err != nil {
		t.Fatalf("hygiene: %v", err)
	}

	var unreclaimed []string
	for _, table := range probed {
		n, err := countAged(ctx, store, table, aged)
		if err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if n > 0 {
			unreclaimed = append(unreclaimed, table)
		}
	}

	if len(unreclaimed) > 0 {
		t.Errorf("these tables are classified retentionAgeBounded but a %d-day-old row SURVIVED a full "+
			"hygiene run, so nothing actually prunes them by age:\n  %v\n"+
			"Either declare a retentionRule that prunes it, make it a child of a lifecycle that does, "+
			"or reclassify it with an honest reason. A classification without enforcement is the exact "+
			"shape of the 2026-06-26 bloat outage.", -reclamationProbeAge, unreclaimed)
	}
}

// countAged counts rows at exactly the probe's timestamp, so the assertion needs no assumption
// about a table's primary key (some are composite, some are not named id).
func countAged(ctx context.Context, store *Store, table, aged string) (int, error) {
	var n int
	err := store.QueryRowContext(ctx,
		fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s = ?", table, cutoffColumnFor(table)), aged).Scan(&n)
	return n, err
}

// TestRetention_EveryUserDecidedTableIsActuallyReclaimed extends the reclamation guard to the
// compliance-governed classes (money, authority, security).
//
// These were the LARGEST instance of the registry's core failure: all nine tables were classified
// retentionUserDecided -- "the user sets the lifetime" -- while having no config knob and no prune
// anywhere in the codebase. It was keep-forever wearing a classification that claimed a choice the
// user was never actually offered. A classification test cannot catch that, because the
// classification is what lied.
//
// Same contract as the age-bounded guard: a row far past the class window must be GONE after a
// real hygiene run. If this fails, retention.* has become decorative again.
func TestRetention_EveryUserDecidedTableIsActuallyReclaimed(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	// Older than the most generous class window (financial, ~7 years).
	aged := now.AddDate(0, 0, -(core.DefaultFinancialRetentionDays + 400)).Format("2006-01-02 15:04:05")

	parents := map[string]string{}
	insReapSession(t, store, "ud-session", "expired", aged)
	parents["session_id"] = "ud-session"
	insReapTurn(t, store, "ud-turn", "ud-session", aged)
	parents["turn_id"] = "ud-turn"

	var probed []string
	for table, class := range retentionClassification {
		if class.bucket != retentionUserDecided {
			continue
		}
		if err := insertProbeRow(ctx, store, table, "ud-probe-"+table, aged, parents); err != nil {
			t.Fatalf("probe fixture for %s: %v", table, err)
		}
		probed = append(probed, table)
	}
	sort.Strings(probed)

	if _, err := store.RunHygiene(ctx, RetentionPolicy{
		QuarantineDays:        core.DefaultMechanicQuarantineRetentionDays,
		SessionDays:           core.DefaultSessionRetentionDays,
		FinancialDays:         core.DefaultFinancialRetentionDays,
		AuditDays:             core.DefaultAuditRetentionDays,
		SecurityDays:          core.DefaultSecurityRetentionDays,
		ScratchpadArchiveDays: core.DefaultScratchpadArchiveRetentionDays,
	}, now); err != nil {
		t.Fatalf("hygiene: %v", err)
	}

	var unreclaimed []string
	for _, table := range probed {
		n, err := countAged(ctx, store, table, aged)
		if err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if n > 0 {
			unreclaimed = append(unreclaimed, table)
		}
	}
	if len(unreclaimed) > 0 {
		t.Errorf("these tables are classified retentionUserDecided -- 'the user sets the lifetime' -- but a "+
			"row far past every class window SURVIVED a full hygiene run, so no lifetime is enforced and "+
			"the classification promises a choice the user does not actually have:\n  %v\n"+
			"Bind each to a retention.* class in userDecidedClasses, or reclassify it honestly as "+
			"retained indefinitely.", unreclaimed)
	}
}

// TestRetention_UserDecidedWindowsAreNotClamped pins educate-never-forbid: a window BELOW the
// advisory floor must be honored, not silently raised to it. The floors exist to inform a
// compliance decision, not to overrule one -- how long the books live is the user's call. (The
// contrast is deliberate: sessions.retention_days IS floored, because that guards the user's data
// against a misconfiguration rather than expressing a compliance choice.)
func TestRetention_UserDecidedWindowsAreNotClamped(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	// 40 days old: well under the 365-day advisory financial floor, but past a user-set 30-day
	// window. An implementation that clamped to the floor would spare this row.
	aged := now.AddDate(0, 0, -40).Format("2006-01-02 15:04:05")
	if err := insertProbeRow(ctx, store, "transactions", "clamp-probe", aged, nil); err != nil {
		t.Fatalf("probe: %v", err)
	}

	if _, err := store.RunHygiene(ctx, RetentionPolicy{
		FinancialDays: 30, // deliberately below the advisory floor
		AuditDays:     core.DefaultAuditRetentionDays,
		SecurityDays:  core.DefaultSecurityRetentionDays,
		SessionDays:   core.DefaultSessionRetentionDays,
	}, now); err != nil {
		t.Fatalf("hygiene: %v", err)
	}

	n, err := countAged(ctx, store, "transactions", aged)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Error("a financial window below the advisory floor must be HONORED, not clamped: the framework " +
			"educates on the consequence and leaves the compliance decision to the user")
	}
}
