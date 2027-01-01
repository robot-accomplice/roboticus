package admin

import (
	"testing"

	"roboticus/cmd/internal/testhelp"
	"roboticus/internal/core"
)

func TestMechanicDaemonEndpoint_DefaultsToBindPort(t *testing.T) {
	testhelp.SetViper(t, "gateway.url", "")

	cfg := core.Config{}
	cfg.Server.Bind = "127.0.0.1"
	cfg.Server.Port = 18789
	if got := mechanicDaemonEndpoint(cfg); got != "http://127.0.0.1:18789" {
		t.Fatalf("endpoint = %q, want http://127.0.0.1:18789", got)
	}

	// empty bind + zero port fall back to loopback + default port
	cfg2 := core.Config{}
	got := mechanicDaemonEndpoint(cfg2)
	if got == "" || got[:7] != "http://" {
		t.Fatalf("fallback endpoint = %q, want http://...", got)
	}
}

func TestMechanicDaemonEndpoint_HonorsGatewayURL(t *testing.T) {
	testhelp.SetViper(t, "gateway.url", "http://example:9999")
	if got := mechanicDaemonEndpoint(core.Config{}); got != "http://example:9999" {
		t.Fatalf("endpoint = %q, want the gateway.url override", got)
	}
}
