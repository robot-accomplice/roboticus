//go:build darwin

package daemon

import (
	"roboticus/internal/testutil"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServiceInstallConfig_MacOSUserLaunchAgentPlist(t *testing.T) {
	cfg := snapshotServiceConfig(ServiceInstallConfig(nil, "/Users/operator/.kopos/kopos.toml"))
	plist, err := renderMacOSLaunchAgentPlist(
		cfg.Name,
		append([]string{"/Users/operator/.local/bin/kopos"}, cfg.Arguments...),
		map[string]string{"HOME": "/Users/operator", "PATH": "/opt/homebrew/bin:/usr/bin"},
		"/Users/operator/.kopos/logs/launchd.out.log",
		"/Users/operator/.kopos/logs/launchd.err.log",
	)
	if err != nil {
		t.Fatalf("renderMacOSLaunchAgentPlist: %v", err)
	}
	for _, want := range []string{
		"<key>Label</key>",
		"<string>kopos</string>",
		"<string>/Users/operator/.local/bin/kopos</string>",
		"<string>serve</string>",
		"<string>--config</string>",
		"<string>/Users/operator/.kopos/kopos.toml</string>",
		"<key>EnvironmentVariables</key>",
		"<key>HOME</key>",
		"<string>/Users/operator</string>",
		"<key>StandardOutPath</key>",
		"<string>/Users/operator/.kopos/logs/launchd.out.log</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Fatalf("plist missing %q:\n%s", want, plist)
		}
	}
}

func TestStartMacOSUserLaunchAgent_ReportsLegacySystemDaemon(t *testing.T) {
	testutil.SetHome(t, t.TempDir())
	legacyDir := t.TempDir()
	origLegacyDir := macOSSystemLaunchDaemonDir
	macOSSystemLaunchDaemonDir = legacyDir
	t.Cleanup(func() { macOSSystemLaunchDaemonDir = origLegacyDir })

	if err := os.WriteFile(filepath.Join(legacyDir, "kopos.plist"), []byte("legacy"), 0o644); err != nil {
		t.Fatalf("seed legacy plist: %v", err)
	}

	err := startMacOSUserLaunchAgent("kopos")
	if err == nil {
		t.Fatal("expected missing user LaunchAgent to return an actionable legacy-service error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "legacy system LaunchDaemon exists") || !strings.Contains(msg, "kopos daemon install") {
		t.Fatalf("missing actionable legacy diagnostic: %v", err)
	}
}
