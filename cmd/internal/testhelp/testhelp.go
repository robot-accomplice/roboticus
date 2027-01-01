// Package testhelp provides shared test helpers for CLI command tests.
package testhelp

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"roboticus/internal/core"

	"github.com/spf13/viper"
)

// SetViper sets a global viper override for one test and restores the exact
// prior state on cleanup. A key that was not set before is cleared with
// Set(key, nil). Restoring "" or 0 instead leaves a set-but-empty override that
// hides the config defaults from every later test in the package.
//
// A scalar or string-list value is also recorded as a process config override, as the
// CLI root records a flag or env value. cmdutil.LoadConfig reads the config file through
// core, not through viper, so without this a test's database.path never reaches the
// command and the command opens the real ~/.roboticus database.
func SetViper(t testing.TB, key string, value any) {
	t.Helper()
	wasSet, old := viper.IsSet(key), viper.Get(key)
	raw, ok := overrideString(value)
	if !ok {
		t.Fatalf("SetViper(%q): a %T value has no env form, so LoadConfig would never see it; use UseConfigFile", key, value)
	}
	viper.Set(key, value)
	setProcessOverride(t, key, raw)
	t.Cleanup(func() {
		if wasSet {
			viper.Set(key, old)
			return
		}
		viper.Set(key, nil)
	})
}

var (
	processOverridesMu sync.Mutex
	processOverrides   = map[string]string{}
)

func setProcessOverride(t testing.TB, key, raw string) {
	processOverridesMu.Lock()
	defer processOverridesMu.Unlock()
	prev, had := processOverrides[key]
	processOverrides[key] = raw
	core.SetProcessConfigOverrides(processOverrides)
	t.Cleanup(func() {
		processOverridesMu.Lock()
		defer processOverridesMu.Unlock()
		if had {
			processOverrides[key] = prev
		} else {
			delete(processOverrides, key)
		}
		core.SetProcessConfigOverrides(processOverrides)
	})
}

// overrideString renders value the way an env variable carries it. Maps and other
// structured values have no env form.
func overrideString(value any) (string, bool) {
	switch v := value.(type) {
	case string, bool, int, int64, float64:
		return fmt.Sprint(v), true
	case []string:
		return strings.Join(v, ","), true
	default:
		return "", false
	}
}

// SetupForbiddenLoopbackTrap points the configured Roboticus port at a trap
// listener. First-party command tests use it to prove commands do not call
// internal HTTP routes.
func SetupForbiddenLoopbackTrap(t *testing.T, handler http.Handler) func() {
	t.Helper()
	server := httptest.NewServer(handler)
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")
	SetViper(t, "server.port", port)
	return server.Close
}

// UseConfigFile points the CLI at a temp config file with the given TOML, for values
// SetViper cannot carry (tables and arrays of tables). LoadConfig decodes that file.
// viper cannot clear a config file path, so with no earlier path the cleanup leaves this
// one in place; t.TempDir deletes the file, and LoadConfig then uses the built-in defaults.
func UseConfigFile(t testing.TB, content string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write test config: %v", err)
	}
	old := viper.ConfigFileUsed()
	viper.SetConfigFile(path)
	t.Cleanup(func() {
		if old != "" {
			viper.SetConfigFile(old)
		}
	})
}
