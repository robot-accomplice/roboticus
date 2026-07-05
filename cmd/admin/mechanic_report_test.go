package admin

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"

	"roboticus/internal/core"
	"roboticus/internal/mechanic"
	"roboticus/testutil"
)

// TestReportMechanicDomains_ReportsStaleSkillReadOnly pins that `check`'s shared
// maintenance report surfaces what `repair` would propose (here a stale skill) and
// mutates NOTHING — the read-only contract that makes check safe to run anytime.
func TestReportMechanicDomains_ReportsStaleSkillReadOnly(t *testing.T) {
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
	var enabled int
	if err := store.QueryRowContext(context.Background(),
		`SELECT enabled FROM skills WHERE name = 'stale-skill'`).Scan(&enabled); err != nil {
		t.Fatalf("query skill: %v", err)
	}
	if enabled != 1 {
		t.Fatal("check must not mutate; the stale skill was disabled by a read-only report")
	}
}
