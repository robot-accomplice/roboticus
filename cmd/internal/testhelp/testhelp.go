// Package testhelp provides shared test helpers for CLI command tests.
package testhelp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

// SetupForbiddenLoopbackTrap points the configured Roboticus port at a trap
// listener. First-party command tests use it to prove commands do not call
// internal HTTP routes.
func SetupForbiddenLoopbackTrap(t *testing.T, handler http.Handler) func() {
	t.Helper()
	server := httptest.NewServer(handler)
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")
	old := viper.GetInt("server.port")
	viper.Set("server.port", port)
	return func() {
		viper.Set("server.port", old)
		server.Close()
	}
}
