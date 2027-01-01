package cmdutil

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/viper"

	"roboticus/internal/core"
	"roboticus/internal/daemoncontrol"
)

// DaemonControlClient builds a control-channel client aimed at the locally
// running daemon: the explicit gateway.url if set, else the configured bind:port
// (loopback-normalized). It is the single construction point for CLI verbs that
// drive a running daemon (breaker reset, upgrade sidecar quiesce, …), so the
// endpoint-resolution rule lives in one place.
func DaemonControlClient() (daemoncontrol.Client, error) {
	cfg, err := LoadConfig()
	if err != nil {
		return daemoncontrol.Client{}, err
	}
	endpoint := strings.TrimSpace(viper.GetString("gateway.url"))
	if endpoint == "" {
		bind := strings.TrimSpace(cfg.Server.Bind)
		if bind == "" || bind == "0.0.0.0" || bind == "::" {
			bind = "127.0.0.1"
		}
		port := cfg.Server.Port
		if port == 0 {
			port = core.DefaultServerPort
		}
		endpoint = fmt.Sprintf("http://%s:%d", bind, port)
	}
	return daemoncontrol.Client{Endpoint: endpoint, Timeout: 10 * time.Second, APIKey: DaemonAPIKey()}, nil
}

// DaemonAPIKey is the one place the CLI reads the key it presents to a running daemon:
// server.api_key, set by --api-key, ROBOTICUS_API_KEY, or the config file (in that order).
// Empty means the daemon is expected to run without a key (loopback only).
func DaemonAPIKey() string {
	return strings.TrimSpace(viper.GetString("server.api_key"))
}
