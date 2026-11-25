// Package testhelp provides shared test helpers for CLI command tests.
package testhelp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

// SetViper sets a global viper override for one test and restores the exact
// prior state on cleanup. A key that was not set before is cleared with
// Set(key, nil). Restoring "" or 0 instead leaves a set-but-empty override that
// hides the config defaults from every later test in the package.
func SetViper(t testing.TB, key string, value any) {
	t.Helper()
	wasSet, old := viper.IsSet(key), viper.Get(key)
	viper.Set(key, value)
	t.Cleanup(func() {
		if wasSet {
			viper.Set(key, old)
			return
		}
		viper.Set(key, nil)
	})
}

// SetupForbiddenLoopbackTrap points the configured Kopos port at a trap
// listener. First-party command tests use it to prove commands do not call
// internal HTTP routes.
func SetupForbiddenLoopbackTrap(t *testing.T, handler http.Handler) func() {
	t.Helper()
	server := httptest.NewServer(handler)
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")
	SetViper(t, "server.port", port)
	return server.Close
}
