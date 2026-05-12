package admin

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestLogsCmd_ReadsConfiguredLogDir(t *testing.T) {
	logDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(logDir, "roboticus.log"), []byte(strings.Join([]string{
		`{"level":"info","message":"boot"}`,
		`{"level":"warn","message":"slow model"}`,
		`{"level":"error","message":"pipeline failed"}`,
	}, "\n")), 0o600); err != nil {
		t.Fatalf("write log fixture: %v", err)
	}
	withLogDir(t, logDir)

	var out bytes.Buffer
	if err := runLogs(context.Background(), 2, "", false, &out); err != nil {
		t.Fatalf("run logs: %v", err)
	}
	got := out.String()
	if strings.Contains(got, "boot") {
		t.Fatalf("logs should tail only last 2 matching lines:\n%s", got)
	}
	for _, want := range []string{"slow model", "pipeline failed"} {
		if !strings.Contains(got, want) {
			t.Fatalf("logs output missing %q:\n%s", want, got)
		}
	}
}

func TestLogsCmd_LevelFilter(t *testing.T) {
	logDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(logDir, "roboticus.log"), []byte(strings.Join([]string{
		`{"level":"info","message":"boot"}`,
		`{"level":"error","message":"pipeline failed"}`,
	}, "\n")), 0o600); err != nil {
		t.Fatalf("write log fixture: %v", err)
	}
	withLogDir(t, logDir)

	var out bytes.Buffer
	if err := runLogs(context.Background(), 10, "error", false, &out); err != nil {
		t.Fatalf("run logs: %v", err)
	}
	got := out.String()
	if strings.Contains(got, "boot") || !strings.Contains(got, "pipeline failed") {
		t.Fatalf("level filter output mismatch:\n%s", got)
	}
}

func withLogDir(t *testing.T, logDir string) {
	t.Helper()
	oldLogDir := viper.GetString("server.log_dir")
	oldProvidersFile := viper.GetString("providers_file")
	oldPrimary := viper.GetString("models.primary")
	oldDB := viper.GetString("database.path")
	viper.Set("server.log_dir", logDir)
	viper.Set("providers_file", filepath.Join(t.TempDir(), "providers.toml"))
	viper.Set("models.primary", "deepseek/deepseek-v4-flash")
	viper.Set("database.path", filepath.Join(t.TempDir(), "roboticus.db"))
	t.Cleanup(func() {
		viper.Set("server.log_dir", oldLogDir)
		viper.Set("providers_file", oldProvidersFile)
		viper.Set("models.primary", oldPrimary)
		viper.Set("database.path", oldDB)
	})
}
