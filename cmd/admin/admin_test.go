package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"roboticus/cmd/internal/testhelp"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestAdminStatsCmd_PartialFailure(t *testing.T) {
	callCount := 0
	cleanup := testhelp.SetupMockAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		// Let the second endpoint fail with a non-JSON response on a closed connection.
		if r.URL.Path == "/api/stats/cache" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"cache unavailable"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": "ok"})
	}))
	defer cleanup()

	// admin stats should not return an error even if one endpoint fails;
	// it prints a warning and continues.
	err := adminStatsCmd.RunE(adminStatsCmd, nil)
	if err != nil {
		t.Fatalf("admin stats with partial failure: %v", err)
	}
	if callCount < 3 {
		t.Errorf("expected at least 3 API calls, got %d", callCount)
	}
}

func TestAdminModelsCmd_DoesNotUseModelsAvailableAPILoopback(t *testing.T) {
	source, err := os.ReadFile("admin.go")
	if err != nil {
		t.Fatalf("read admin.go: %v", err)
	}
	if strings.Contains(string(source), "/api/models/available") {
		t.Fatalf("admin models must not call /api/models/available")
	}
}

func TestAdminModelsCmd_LocalConfigInventory(t *testing.T) {
	withAdminModelsConfig(t)

	out := captureAdminStdout(t, func() {
		if err := adminModelsCmd.RunE(adminModelsCmd, nil); err != nil {
			t.Fatalf("admin models local inventory: %v", err)
		}
	})

	for _, want := range []string{
		`"name": "deepseek"`,
		`"health_state": "unknown"`,
		`"evidence": "local_config_only"`,
		`"primary": "deepseek/deepseek-v4-flash"`,
		`"ollama/gemma4"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}

func withAdminModelsConfig(t *testing.T) {
	t.Helper()
	oldPrimary := viper.GetString("models.primary")
	oldFallbacks := viper.GetStringSlice("models.fallbacks")
	oldProvidersFile := viper.GetString("providers_file")
	oldPort := viper.GetInt("server.port")
	viper.Set("models.primary", "deepseek/deepseek-v4-flash")
	viper.Set("models.fallbacks", []string{"ollama/gemma4"})
	viper.Set("providers_file", filepath.Join(t.TempDir(), "providers.toml"))
	viper.Set("server.port", 18789)
	t.Cleanup(func() {
		viper.Set("models.primary", oldPrimary)
		viper.Set("models.fallbacks", oldFallbacks)
		viper.Set("providers_file", oldProvidersFile)
		viper.Set("server.port", oldPort)
	})
}

func captureAdminStdout(t *testing.T, fn func()) string {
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
		_, _ = buf.ReadFrom(read)
		close(done)
	}()
	fn()
	_ = write.Close()
	os.Stdout = original
	<-done
	return buf.String()
}
