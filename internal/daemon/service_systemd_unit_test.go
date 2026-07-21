package daemon

import (
	"os/user"
	"roboticus/testutil"
	"runtime"
	"strings"
	"testing"
)

// TestRoboticusSystemdScript pins the I5 fix: the custom unit corrects the
// kardianos default's RestartSec=120 (a 2-minute restart blackout) to a sane
// value, while preserving User= templating and the install target.
func TestRoboticusSystemdScript(t *testing.T) {
	if !strings.Contains(roboticusSystemdScript, "RestartSec=3") {
		t.Error("custom systemd unit must set a sane RestartSec=3")
	}
	if strings.Contains(roboticusSystemdScript, "RestartSec=120") {
		t.Error("custom systemd unit must NOT keep the kardianos default RestartSec=120")
	}
	for _, want := range []string{"{{if .UserName}}User={{.UserName}}{{end}}", "[Install]", "WantedBy=multi-user.target", "ExecStart="} {
		if !strings.Contains(roboticusSystemdScript, want) {
			t.Errorf("custom systemd unit missing %q (must mirror the kardianos default)", want)
		}
	}
}

// TestInstallingUserHome pins the I4 fix: under sudo, resolve SUDO_USER's home
// rather than root's /root, and never treat root as the install user.
func TestInstallingUserHome(t *testing.T) {
	// SUDO_USER unset -> no User=, HOME from env (the non-sudo path).
	t.Setenv("SUDO_USER", "")
	testutil.SetHome(t, "/home/tester")
	if u, h := installingUserHome(); u != "" || h != "/home/tester" {
		t.Errorf("no SUDO_USER: got (%q,%q), want (\"\",\"/home/tester\")", u, h)
	}

	// SUDO_USER=root is ignored (root is not the real install user).
	t.Setenv("SUDO_USER", "root")
	if u, _ := installingUserHome(); u != "" {
		t.Errorf("SUDO_USER=root must be ignored, got user %q", u)
	}

	// SUDO_USER=<a real non-root user> resolves their home.
	cur, err := user.Current()
	if err != nil {
		t.Skip("cannot resolve current user")
	}
	if cur.Username == "root" {
		t.Skip("test runner is root; the non-root resolution path is covered on non-root hosts")
	}
	t.Setenv("SUDO_USER", cur.Username)
	if u, h := installingUserHome(); u != cur.Username || h != cur.HomeDir {
		t.Errorf("SUDO_USER=%s: got (%q,%q), want (%q,%q)", cur.Username, u, h, cur.Username, cur.HomeDir)
	}
}

// TestServiceInstallConfigResolvesSudoUser verifies the resolved User=/HOME (and,
// on Linux, the corrected systemd unit) land on the install config.
func TestServiceInstallConfigResolvesSudoUser(t *testing.T) {
	cur, err := user.Current()
	if err != nil || cur.Username == "root" {
		t.Skip("needs a resolvable non-root current user")
	}
	t.Setenv("SUDO_USER", cur.Username)
	cfg := ServiceInstallConfig(nil, "/etc/roboticus/roboticus.toml")
	if cfg.UserName != cur.Username {
		t.Errorf("UserName=%q, want %q (run as the installing user, not root)", cfg.UserName, cur.Username)
	}
	if cfg.EnvVars["HOME"] != cur.HomeDir {
		t.Errorf("HOME=%q, want %q (the installing user's home, not /root)", cfg.EnvVars["HOME"], cur.HomeDir)
	}
	if runtime.GOOS == "linux" {
		if cfg.Option[optionSystemdScriptKey] != roboticusSystemdScript {
			t.Error("linux install must use the RestartSec-corrected systemd unit")
		}
	}
}
