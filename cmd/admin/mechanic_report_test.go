package admin

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"

	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/mechanic"
	"kopos/testutil"
)

// TestReportMechanicDomains_ReportsStaleSkillReadOnly pins that `check`'s shared
// maintenance report surfaces what `repair` would propose (here a stale skill) and
// mutates NOTHING — the read-only contract that makes check safe to run anytime.
func TestReportMechanicDomains_ReportsStaleSkillReadOnly(t *testing.T) {
	testutil.SetHome(t, t.TempDir()) // keep the operator's real ~/.kopos keystore out of reach
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	store := testutil.TempStore(t)
	cold := time.Now().UTC().AddDate(0, 0, -100).Format("2006-01-02T15:04:05Z")
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO skills (id, name, kind, source_path, content_hash, enabled, last_used_at)
		 VALUES ('sk-1', 'stale-skill', 'instruction', '/skills/stale.md', 'hash', 1, ?)`, cold); err != nil {
		t.Fatalf("insert skill: %v", err)
	}

	cfg := &core.Config{}
	cfg.Learning.StaleProceduralDays = 30 // >0 keeps staleness detection enabled
	deps := mechanic.Deps{Store: store, Config: cfg}

	getOut := captureStdout(t)
	proposed, err := reportMechanicDomains(context.Background(), deps)
	out := getOut()
	if err != nil {
		t.Fatalf("reportMechanicDomains: %v", err)
	}
	if !proposed {
		t.Fatal("expected the stale skill to be proposed in the read-only report")
	}
	if !strings.Contains(out, "stale-skill") {
		t.Fatalf("report omitted the stale skill:\n%s", out)
	}

	// Read-only contract: the skill must still be enabled — check never mutates.
	if got := skillEnabledFlagAdmin(t, store, "stale-skill"); got != 1 {
		t.Fatal("check must not mutate; the stale skill was disabled by a read-only report")
	}
}

// TestRepairMechanicDomains_AppliesOnlyOnConfirmation pins the mutation gate: the
// repair fold proposes across all domains but applies NOTHING unless the operator
// confirms — and on confirmation the reversible action (skill enabled=0) is applied.
func TestRepairMechanicDomains_AppliesOnlyOnConfirmation(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	// NAME the instance. An empty Config leaves Database.Path unset, core.InstanceDir
	// then falls back to the operator's live ~/.kopos, and this test confirms
	// every prompt, so the disk domain reclaimed real production model weights.
	// The store below is already isolated; the INSTANCE has to be isolated too.
	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(t.TempDir(), "state.db")
	cfg.Learning.StaleProceduralDays = 30

	// Declined: nothing changes.
	declined := staleSkillStoreAdmin(t)
	getOut := captureStdout(t)
	if err := repairMechanicDomains(context.Background(), mechanic.Deps{Store: declined, Config: cfg},
		func(string, int, int) mechanicDecision { return decideNo }); err != nil {
		_ = getOut()
		t.Fatalf("repairMechanicDomains (declined): %v", err)
	}
	_ = getOut()
	if got := skillEnabledFlagAdmin(t, declined, "stale-skill"); got != 1 {
		t.Fatal("declined repair must not mutate; the stale skill was disabled")
	}

	// Confirmed: the reversible retirement is applied.
	confirmed := staleSkillStoreAdmin(t)
	getOut = captureStdout(t)
	if err := repairMechanicDomains(context.Background(), mechanic.Deps{Store: confirmed, Config: cfg},
		func(string, int, int) mechanicDecision { return decideYes }); err != nil {
		_ = getOut()
		t.Fatalf("repairMechanicDomains (confirmed): %v", err)
	}
	_ = getOut()
	if got := skillEnabledFlagAdmin(t, confirmed, "stale-skill"); got != 0 {
		t.Fatal("confirmed repair must retire the stale skill (enabled=0)")
	}
}

func staleSkillStoreAdmin(t *testing.T) *db.Store {
	t.Helper()
	store := testutil.TempStore(t)
	cold := time.Now().UTC().AddDate(0, 0, -100).Format("2006-01-02T15:04:05Z")
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO skills (id, name, kind, source_path, content_hash, enabled, last_used_at)
		 VALUES ('sk-1', 'stale-skill', 'instruction', '/skills/stale.md', 'hash', 1, ?)`, cold); err != nil {
		t.Fatalf("insert skill: %v", err)
	}
	return store
}

func skillEnabledFlagAdmin(t *testing.T, store *db.Store, name string) int {
	t.Helper()
	var enabled int
	if err := store.QueryRowContext(context.Background(),
		`SELECT enabled FROM skills WHERE name = ?`, name).Scan(&enabled); err != nil {
		t.Fatalf("query skill %q: %v", name, err)
	}
	return enabled
}
