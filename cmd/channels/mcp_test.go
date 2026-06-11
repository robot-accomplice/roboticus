package channels

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/cmd/internal/testhelp"
	"roboticus/internal/core"

	"github.com/spf13/viper"
)

func TestMCPControls_DoNotUseAPILoopback(t *testing.T) {
	configureMCPTestServers(t)
	apiCalls := 0
	cleanup := testhelp.SetupForbiddenLoopbackTrap(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer cleanup()

	tests := []struct {
		name string
		run  func() error
	}{
		{name: "connect", run: func() error { return mcpConnectCmd.RunE(mcpConnectCmd, []string{"bad"}) }},
		{name: "disconnect", run: func() error { return mcpDisconnectCmd.RunE(mcpDisconnectCmd, []string{"bad"}) }},
		{name: "test", run: func() error { return mcpTestCmd.RunE(mcpTestCmd, []string{"bad"}) }},
		{name: "validate-sse", run: func() error { return mcpValidateSSECmd.RunE(mcpValidateSSECmd, []string{"bad"}) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.run()
			if err != nil && strings.Contains(err.Error(), "non-REST") {
				t.Fatalf("%s error = %v, want local MCP diagnostic behavior", tt.name, err)
			}
		})
	}
	if apiCalls != 0 {
		t.Fatalf("MCP controls made %d API call(s), want 0", apiCalls)
	}
}

func TestMCPListCmd_UsesSharedTableGrammar(t *testing.T) {
	configureMCPTestServers(t)
	restoreOutput := captureChannelsStdout(t)
	configureChannelsHumanOutput(t)

	if err := mcpListCmd.RunE(mcpListCmd, nil); err != nil {
		t.Fatalf("mcp list: %v", err)
	}
	out := restoreOutput()
	for _, required := range []string{"Server", "Enabled", "Transport", core.CLIRuleChar, "bad", "unsupported"} {
		if !strings.Contains(out, required) {
			t.Fatalf("mcp list output missing %q:\n%s", required, out)
		}
	}
}

func configureMCPTestServers(t *testing.T) {
	t.Helper()
	oldServers := viper.Get("mcp.servers")
	oldPort := viper.GetInt("server.port")
	oldDBPath := viper.GetString("database.path")
	viper.Set("server.port", 18789)
	viper.Set("database.path", filepath.Join(t.TempDir(), "mcp.db"))
	viper.Set("mcp.servers", []map[string]any{{
		"name":      "bad",
		"enabled":   true,
		"transport": "unsupported",
	}})
	t.Cleanup(func() {
		viper.Set("mcp.servers", oldServers)
		viper.Set("server.port", oldPort)
		viper.Set("database.path", oldDBPath)
	})
}
