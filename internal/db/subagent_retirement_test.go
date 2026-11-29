package db

import (
	"context"
	"sort"
	"testing"
)

// Retirement must follow LAST USE, not creation age. The defect this guards: an active subagent
// created 31 days ago was deleted even though it ran a session yesterday.

func seedSubagent(t *testing.T, store *Store, id, name, role string, enabled int, createdAgo string) {
	t.Helper()
	_, err := store.ExecContext(context.Background(),
		`INSERT INTO sub_agents (id, name, model, role, enabled, created_at, last_used_at)
		 VALUES (?, ?, 'm', ?, ?, datetime('now', ?), datetime('now'))`,
		id, name, role, enabled, createdAgo)
	if err != nil {
		t.Fatalf("seed subagent %s: %v", name, err)
	}
}

func seedSessionActivity(t *testing.T, store *Store, agentID, updatedAgo string) {
	t.Helper()
	// Epoch ms, because that is what the migrated schema stores (KOP-434). A text timestamp
	// here would keep TEXT affinity and let datetime() parse it, hiding the type mismatch
	// this fixture exists to expose.
	_, err := store.ExecContext(context.Background(),
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES (?, ?, ?, 'archived',
		         CAST(unixepoch('now', '-500 days') AS INTEGER) * 1000,
		         CAST(unixepoch('now', ?) AS INTEGER) * 1000)`,
		NewID(), agentID, NewID(), updatedAgo)
	if err != nil {
		t.Fatalf("seed session for %s: %v", agentID, err)
	}
}

func seedDelegation(t *testing.T, store *Store, subagent, status, createdAgo string) {
	t.Helper()
	_, err := store.ExecContext(context.Background(),
		`INSERT INTO agent_delegation_outcomes (id, subagent_id, status, created_at)
		 VALUES (?, ?, ?, datetime('now', ?))`,
		NewID(), subagent, status, createdAgo)
	if err != nil {
		t.Fatalf("seed delegation for %s: %v", subagent, err)
	}
}

func candidateNames(cs []SubagentRetirementCandidate) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Name)
	}
	sort.Strings(out)
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// seedRetirementFixture builds one subagent per rule. Only "idle", "stale-session" and
// "startup-touched" are unused past the threshold; every other row must survive.
func seedRetirementFixture(t *testing.T, store *Store) {
	t.Helper()
	// Old, but a session ran yesterday (session keyed by name): in use.
	seedSubagent(t, store, "id-busy", "busy", "subagent", 1, "-400 days")
	seedSessionActivity(t, store, "busy", "-1 days")
	// Old, but delegated to 5 days ago (by id); a failed delegation is still use.
	seedSubagent(t, store, "id-delegated", "delegated", "specialist", 1, "-400 days")
	seedDelegation(t, store, "id-delegated", "failed", "-5 days")
	// Created recently, never used: still inside its grace window.
	seedSubagent(t, store, "id-new", "new", "subagent", 1, "-2 days")
	// Old and never used.
	seedSubagent(t, store, "id-idle", "idle", "subagent", 1, "-400 days")
	// Old; last real use 60 days ago.
	seedSubagent(t, store, "id-stale", "stale-session", "subagent", 1, "-400 days")
	seedSessionActivity(t, store, "stale-session", "-60 days")
	// sub_agents.last_used_at = now for EVERY row (daemon startup stamps it); it must not
	// count as use, so this idle row is retired too.
	seedSubagent(t, store, "id-touched", "startup-touched", "subagent", 1, "-90 days")
	// Not retirement scope: observer role, already-disabled agent.
	seedSubagent(t, store, "id-observer", "observer", "observer", 1, "-400 days")
	seedSubagent(t, store, "id-off", "already-off", "subagent", 0, "-400 days")
}

var wantRetired = []string{"idle", "stale-session", "startup-touched"}

func TestSubagentRetirementCandidates_ByLastUseNotCreation(t *testing.T) {
	store := testTempStore(t)
	seedRetirementFixture(t, store)

	got, err := ListSubagentRetirementCandidates(context.Background(), store)
	if err != nil {
		t.Fatalf("list candidates: %v", err)
	}
	if names := candidateNames(got); !equalStrings(names, wantRetired) {
		t.Fatalf("candidates = %v, want %v", names, wantRetired)
	}
	for _, c := range got {
		if c.Name == "stale-session" && c.LastUsedAt == c.CreatedAt {
			t.Errorf("stale-session last_used_at = created_at %q; want the 60-day-old session time", c.LastUsedAt)
		}
	}
}

func TestRetireUnusedSubagents_DisablesAndAuditsEachRetiredAgent(t *testing.T) {
	store := testTempStore(t)
	seedRetirementFixture(t, store)
	ctx := context.Background()

	candidates, err := ListSubagentRetirementCandidates(ctx, store)
	if err != nil {
		t.Fatalf("list candidates: %v", err)
	}
	retired, err := RetireUnusedSubagents(ctx, store, "api")
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	// The preview and the action share one definition of "unused".
	if a, b := candidateNames(candidates), candidateNames(retired); !equalStrings(a, b) {
		t.Fatalf("retired %v != candidates %v", b, a)
	}

	// Retirement disables; it never deletes. Every row is still present.
	var total int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM sub_agents`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 8 {
		t.Fatalf("sub_agents rows = %d, want 8 (retire must not delete)", total)
	}
	rows, err := store.QueryContext(ctx, `SELECT name FROM sub_agents WHERE enabled = 1 ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var enabled []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		enabled = append(enabled, n)
	}
	_ = rows.Close()
	if want := []string{"busy", "delegated", "new", "observer"}; !equalStrings(enabled, want) {
		t.Fatalf("still enabled = %v, want %v", enabled, want)
	}

	// One audit row per retired agent, with the last use the decision saw.
	byName := map[string]SubagentRetirementCandidate{}
	for _, c := range candidates {
		byName[c.Name] = c
	}
	arows, err := store.QueryContext(ctx,
		`SELECT subagent_id, name, last_used_at, reason, actor FROM subagent_retirements ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = arows.Close() }()
	var audited []string
	for arows.Next() {
		var id, name, lastUsed, reason, actor string
		if err := arows.Scan(&id, &name, &lastUsed, &reason, &actor); err != nil {
			t.Fatal(err)
		}
		audited = append(audited, name)
		c := byName[name]
		if id != c.ID || lastUsed != c.LastUsedAt || lastUsed == "" {
			t.Errorf("audit %s: id=%q last_used=%q, want id=%q last_used=%q", name, id, lastUsed, c.ID, c.LastUsedAt)
		}
		if reason != SubagentRetirementReason || actor != "api" {
			t.Errorf("audit %s: reason=%q actor=%q", name, reason, actor)
		}
	}
	if !equalStrings(audited, wantRetired) {
		t.Fatalf("audited %v, want %v", audited, wantRetired)
	}

	// A second run finds nothing: retired agents are disabled, so they leave scope.
	again, err := RetireUnusedSubagents(ctx, store, "api")
	if err != nil || len(again) != 0 {
		t.Fatalf("second retire = %v, %v; want none", candidateNames(again), err)
	}
}
