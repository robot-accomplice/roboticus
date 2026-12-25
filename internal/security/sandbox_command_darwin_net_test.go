//go:build darwin

package security

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfineCommandNoNetwork_DarwinProfileAndEnforcement(t *testing.T) {
	if !NetworkIsolationSupported() {
		t.Fatal("expected NetworkIsolationSupported() == true on darwin")
	}
	root := t.TempDir()

	// Normal ConfineCommand must NOT include (deny network*).
	_, normalArgs, _, err := ConfineCommand("/bin/sh", []string{"-c", "true"}, os.Environ(), []string{root}, nil)
	if err != nil {
		t.Fatalf("ConfineCommand: %v", err)
	}
	if len(normalArgs) < 2 || strings.Contains(normalArgs[1], "(deny network*)") {
		t.Fatalf("normal ConfineCommand unexpectedly denied network: %v", normalArgs)
	}

	// ConfineCommandNoNetwork MUST include (deny network*).
	bin, netArgs, env, err := ConfineCommandNoNetwork("/bin/sh", []string{"-c", "touch " + filepath.Join(root, "ok.txt")}, os.Environ(), []string{root}, nil)
	if err != nil {
		t.Fatalf("ConfineCommandNoNetwork: %v", err)
	}
	if len(netArgs) < 2 || !strings.Contains(netArgs[1], "(deny network*)") {
		t.Fatalf("ConfineCommandNoNetwork missing (deny network*) in profile: %v", netArgs)
	}

	// Verify writes inside writable root still work under network-isolated Seatbelt.
	cmd := exec.Command(bin, netArgs...)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		// Nested sandbox environments may disallow spawning sandbox-exec inside a sandbox.
		if strings.Contains(string(out), "sandbox_apply") || strings.Contains(string(out), "Operation not permitted") {
			t.Skipf("nested sandbox-exec unavailable in this environment: %s", strings.TrimSpace(string(out)))
		}
		t.Fatalf("ConfineCommandNoNetwork local write failed: %v (%s)", err, string(out))
	}
	if _, err := os.Stat(filepath.Join(root, "ok.txt")); err != nil {
		t.Fatalf("expected ok.txt inside writable root: %v", err)
	}

	// Verify opening a TCP socket fails under (deny network*).
	py, err := exec.LookPath("python3")
	if err != nil {
		return
	}
	sockScript := `import socket, sys
s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
try:
    s.bind(("127.0.0.1", 0))
    sys.exit(0)
except OSError:
    sys.exit(42)
`
	bin2, args2, env2, err := ConfineCommandNoNetwork(py, []string{"-c", sockScript}, os.Environ(), []string{root}, nil)
	if err != nil {
		t.Fatalf("ConfineCommandNoNetwork python3: %v", err)
	}
	cmd2 := exec.Command(bin2, args2...)
	cmd2.Env = env2
	err = cmd2.Run()
	if err == nil {
		t.Fatal("expected socket bind to fail under ConfineCommandNoNetwork, but it succeeded")
	}
}
