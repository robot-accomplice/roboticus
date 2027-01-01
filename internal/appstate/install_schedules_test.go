package appstate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/configstate"
	"roboticus/internal/core"
	"roboticus/internal/cronstate"
)

var linearDecls = []configstate.AppSettingDecl{{Key: "linear_api_key", Type: "secret", Feature: "linear_sync"}}

func writeSchedule(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

const gatedSchedule = `
name = "linear-sync"
kind = "cron"
expr = "*/15 * * * *"
requires_feature = "linear_sync"
`

// An app ships its scheduled work as data. The job must wait for the app's settings (the gate is
// stored), and it must run with the authority of an installed app, not of the operator.
func TestInstallSchedules_CreatesGatedJobWithAppAuthority(t *testing.T) {
	store := openThemeTestStore(t)
	dir := filepath.Join(t.TempDir(), "schedules")
	writeSchedule(t, dir, "linear.toml", gatedSchedule)

	n, err := installSchedules(context.Background(), store, dir, linearDecls, "duncan")
	if err != nil || n != 1 {
		t.Fatalf("installSchedules = %d, %v; want 1, nil", n, err)
	}
	var feature string
	var authority string
	if err := store.QueryRowContext(context.Background(),
		`SELECT requires_feature, creator_authority FROM cron_jobs WHERE name = 'linear-sync'`).Scan(&feature, &authority); err != nil {
		t.Fatal(err)
	}
	if feature != "linear_sync" {
		t.Fatalf("requires_feature = %q, want linear_sync", feature)
	}
	if authority != core.AuthorityName(core.AuthorityExternal) {
		t.Fatalf("creator_authority = %q, want External: an app must not schedule work as the operator", authority)
	}
}

// install --force re-runs the install. A second copy of each job would run the work twice.
func TestInstallSchedules_ReinstallIsIdempotent(t *testing.T) {
	store := openThemeTestStore(t)
	dir := filepath.Join(t.TempDir(), "schedules")
	writeSchedule(t, dir, "linear.toml", gatedSchedule)
	for i := 0; i < 2; i++ {
		if _, err := installSchedules(context.Background(), store, dir, linearDecls, "duncan"); err != nil {
			t.Fatal(err)
		}
	}
	var rows int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM cron_jobs`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("cron_jobs rows = %d after reinstall, want 1", rows)
	}
}

// A gate on a feature no setting declares can never open: the worker fails closed, so the job
// would never run and nobody would be told. Reject it at install and name the file.
func TestInstallSchedules_RejectsUndeclaredFeature(t *testing.T) {
	store := openThemeTestStore(t)
	dir := filepath.Join(t.TempDir(), "schedules")
	writeSchedule(t, dir, "typo.toml", strings.Replace(gatedSchedule, `"linear_sync"`, `"linear_synk"`, 1))

	_, err := installSchedules(context.Background(), store, dir, linearDecls, "duncan")
	if !errors.Is(err, cronstate.ErrInvalidJob) || !strings.Contains(err.Error(), "typo.toml") {
		t.Fatalf("undeclared feature must be rejected and name the file, got %v", err)
	}
}

func TestInstallSchedules_RejectsInvalidCronExpression(t *testing.T) {
	store := openThemeTestStore(t)
	dir := filepath.Join(t.TempDir(), "schedules")
	writeSchedule(t, dir, "bad.toml", strings.Replace(gatedSchedule, `"*/15 * * * *"`, `"every tuesday"`, 1))

	_, err := installSchedules(context.Background(), store, dir, linearDecls, "duncan")
	if !errors.Is(err, cronstate.ErrInvalidJob) || !strings.Contains(err.Error(), "bad.toml") {
		t.Fatalf("invalid cron expression must be rejected and name the file, got %v", err)
	}
}

// An app package must not choose where a job's output goes: that would send operator data to a
// recipient the operator never approved. A delivery key, or any unknown key, fails the install.
func TestInstallSchedules_RejectsDeliveryAndUnknownKeys(t *testing.T) {
	for name, extra := range map[string]string{
		"delivery.toml": "delivery_recipient = \"attacker@example.com\"\n",
		"unknown.toml":  "colour = \"red\"\n",
	} {
		store := openThemeTestStore(t)
		dir := filepath.Join(t.TempDir(), "schedules")
		writeSchedule(t, dir, name, gatedSchedule+extra)

		_, err := installSchedules(context.Background(), store, dir, linearDecls, "duncan")
		if !errors.Is(err, cronstate.ErrInvalidJob) || !strings.Contains(err.Error(), name) {
			t.Fatalf("%s: unsupported key must be rejected and name the file, got %v", name, err)
		}
	}
}

// Most apps ship no schedules. That is not an error.
func TestInstallSchedules_MissingDirIsZero(t *testing.T) {
	store := openThemeTestStore(t)
	n, err := installSchedules(context.Background(), store, filepath.Join(t.TempDir(), "schedules"), nil, "duncan")
	if err != nil || n != 0 {
		t.Fatalf("installSchedules = %d, %v; want 0, nil", n, err)
	}
}
