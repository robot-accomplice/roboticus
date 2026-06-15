package models

// Code organization: test file split by responsibility (~500-line cap).

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"roboticus/internal/core"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func withModelsListConfig(t *testing.T, dbPath string) {
	t.Helper()
	oldDB := viper.GetString("database.path")
	oldPrimary := viper.GetString("models.primary")
	oldFallbacks := viper.GetStringSlice("models.fallbacks")
	oldProvidersFile := viper.GetString("providers_file")
	oldPort := viper.GetInt("server.port")
	viper.Set("database.path", dbPath)
	viper.Set("models.primary", "openrouter/openai/gpt-4o-mini")
	viper.Set("models.fallbacks", []string{"ollama/gemma4"})
	viper.Set("providers_file", filepath.Join(t.TempDir(), "providers.toml"))
	viper.Set("server.port", 18789)
	t.Cleanup(func() {
		viper.Set("database.path", oldDB)
		viper.Set("models.primary", oldPrimary)
		viper.Set("models.fallbacks", oldFallbacks)
		viper.Set("providers_file", oldProvidersFile)
		viper.Set("server.port", oldPort)
	})
}

func testModelsConfig(primary string, fallbacks []string) core.Config {
	cfg := core.DefaultConfig()
	cfg.Models.Primary = primary
	cfg.Models.Fallback = fallbacks
	return cfg
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	original := os.Stdout
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe stdout: %v", err)
	}
	os.Stdout = write
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&buf, read)
		close(done)
	}()
	defer func() {
		os.Stdout = original
		_ = read.Close()
	}()
	fn()
	_ = write.Close()
	<-done
	return buf.String()
}

// readModelsPackageSource concatenates every non-test Go source file in the
// package directory. Source-invariant tests assert package-wide properties
// (no API loopback, direct pipeline usage, conservative cost labels); the code
// they inspect is split across models*.go sibling files for the ~500-line cap,
// so the invariant is checked against the whole package, not one filename.
func readModelsPackageSource(t *testing.T) string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	var b strings.Builder
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		b.Write(data)
		b.WriteByte('\n')
	}
	return b.String()
}
