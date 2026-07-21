//go:build darwin

package daemon

import (
	"os"
	"path/filepath"
	"roboticus/testutil"
	"strings"
	"testing"
)

func TestServiceInstallConfig_MacOSUserLaunchAgentPlist(t *testing.T) {
	cfg := snapshotServiceConfig(ServiceInstallConfig(nil, "/Users/jmachen/.roboticus/roboticus.toml"))
	plist, err := renderMacOSLaunchAgentPlist(
		cfg.Name,
		append([]string{"/Users/jmachen/.local/bin/roboticus"}, cfg.Arguments...),
		map[string]string{"HOME": "/Users/jmachen", "PATH": "/opt/homebrew/bin:/usr/bin"},
		"/Users/jmachen/.roboticus/logs/launchd.out.log",
		"/Users/jmachen/.roboticus/logs/launchd.err.log",
	)
	if err != nil {
		t.Fatalf("renderMacOSLaunchAgentPlist: %v", err)
	}
	for _, want := range []string{
		"<key>Label</key>",
		"<string>roboticus</string>",
		"<string>/Users/jmachen/.local/bin/roboticus</string>",
		"<string>serve</string>",
		"<string>--config</string>",
		"<string>/Users/jmachen/.roboticus/roboticus.toml</string>",
		"<key>EnvironmentVariables</key>",
		"<key>HOME</key>",
		"<string>/Users/jmachen</string>",
		"<key>StandardOutPath</key>",
		"<string>/Users/jmachen/.roboticus/logs/launchd.out.log</string>",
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

	if err := os.WriteFile(filepath.Join(legacyDir, "roboticus.plist"), []byte("legacy"), 0o644); err != nil {
		t.Fatalf("seed legacy plist: %v", err)
	}

	err := startMacOSUserLaunchAgent("roboticus")
	if err == nil {
		t.Fatal("expected missing user LaunchAgent to return an actionable legacy-service error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "legacy system LaunchDaemon exists") || !strings.Contains(msg, "roboticus daemon install") {
		t.Fatalf("missing actionable legacy diagnostic: %v", err)
	}
}
