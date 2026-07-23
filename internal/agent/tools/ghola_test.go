package tools

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"roboticus/internal/proc"
)

func TestGholaValidateTargetURL_RejectsPrivateHost(t *testing.T) {
	for _, raw := range []string{
		"http://127.0.0.1/foo",
		"http://localhost/",
		"http://192.168.1.1/",
	} {
		if _, err := gholaValidateTargetURL(raw); err == nil {
			t.Fatalf("expected error for %q", raw)
		}
	}
}

func TestGholaValidateTargetURL_AcceptsHTTPS(t *testing.T) {
	// Validation must not depend on live DNS. example.com is not a literal
	// private address, so it falls through to a real lookup, which hung the full
	// timeout and flaked the macOS race job on a restricted CI runner. Inject a
	// deterministic public-IP resolver so the SSRF pre-flight is exercised
	// without touching the network.
	orig := privateHostResolver
	privateHostResolver = &sequenceResolver{answers: [][]net.IPAddr{{{IP: net.ParseIP("93.184.216.34")}}}}
	defer func() { privateHostResolver = orig }()

	u, err := gholaValidateTargetURL("https://example.com/path")
	if err != nil {
		t.Fatal(err)
	}
	if u.Hostname() != "example.com" {
		t.Fatalf("host = %q", u.Hostname())
	}
}

// TestGholaValidateTargetURL_DNSFailureFailsClosed pins the SSRF posture: a
// public-looking host whose DNS resolution fails must be BLOCKED, not allowed
// through. The bounded-timeout lookup returning an error keeps the guard
// fail-closed instead of hanging.
func TestGholaValidateTargetURL_DNSFailureFailsClosed(t *testing.T) {
	orig := privateHostResolver
	privateHostResolver = errResolver{}
	defer func() { privateHostResolver = orig }()

	if _, err := gholaValidateTargetURL("https://example.com/path"); err == nil {
		t.Fatal("expected validation to fail closed when DNS resolution fails")
	}
}

type errResolver struct{}

func (errResolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	return nil, errors.New("dns lookup failed")
}

func TestGholaArgv_URLLast(t *testing.T) {
	argv := gholaArgv("POST", map[string]string{"Content-Type": "application/json"}, `{"a":1}`, "https://api.example.com/x", 30000, "", false)
	if len(argv) < 2 {
		t.Fatalf("argv too short: %v", argv)
	}
	if got := argv[len(argv)-1]; got != "https://api.example.com/x" {
		t.Fatalf("last arg = %q, want URL", got)
	}
	var sawL, sawTimeout bool
	for i, a := range argv {
		if a == "-L" {
			sawL = true
		}
		if a == "--timeout" && i+1 < len(argv) && argv[i+1] == "30000" {
			sawTimeout = true
		}
	}
	if !sawL {
		t.Fatalf("expected -L in argv: %v", argv)
	}
	if !sawTimeout {
		t.Fatalf("expected --timeout 30000 in argv: %v", argv)
	}
	for _, a := range argv {
		if a == "--impersonate" {
			t.Fatalf("API-style POST should not impersonate: %v", argv)
		}
		if a == "-i" {
			t.Fatalf("API-style POST should not use -i: %v", argv)
		}
	}
}

func TestGholaArgv_DocumentGETUsesDerivedBrowserProfile(t *testing.T) {
	argv := gholaArgv("", nil, "", "https://example.com/", 5000, "chrome", true)
	var sawImpersonate, sawI bool
	for i := 0; i < len(argv)-1; i++ {
		if argv[i] == "--impersonate" && argv[i+1] == "chrome" {
			sawImpersonate = true
		}
		if argv[i] == "-i" {
			sawI = true
		}
	}
	if !sawImpersonate || !sawI {
		t.Fatalf("expected --impersonate chrome and -i for document GET: %v", argv)
	}
}

func TestGholaDeriveClientOpts(t *testing.T) {
	imp, hdr := gholaDeriveClientOpts("", "")
	if imp != "chrome" || !hdr {
		t.Fatalf("plain GET: got %q %v", imp, hdr)
	}
	imp, hdr = gholaDeriveClientOpts("GET", "")
	if imp != "chrome" || !hdr {
		t.Fatalf("explicit GET: got %q %v", imp, hdr)
	}
	imp, hdr = gholaDeriveClientOpts("POST", `{"x":1}`)
	if imp != "" || hdr {
		t.Fatalf("POST+body: got %q %v want empty,false", imp, hdr)
	}
	imp, hdr = gholaDeriveClientOpts("GET", "x=1")
	if imp != "" || hdr {
		t.Fatalf("GET+body: got %q %v", imp, hdr)
	}
	imp, hdr = gholaDeriveClientOpts("HEAD", "")
	if imp != "chrome" || !hdr {
		t.Fatalf("HEAD: got %q %v", imp, hdr)
	}
}

// gholaGrandchildPrefix tags the one line the stand-in binary prints that this test parses.
const gholaGrandchildPrefix = "ghola-grandchild-pid="

// THE WIRING. Everything else in this file inspects argv, URL validation and the schema, so reverting
// Execute's proc.RunInTurn to a plain cmd.Run leaves the whole suite green -- a second production
// writer with no test behind it.
//
// The real ghola binary is not available to a test (it is an optional, operator-installed external
// CLI, which is exactly why GholaTool carries an Executable field at all), so the wiring is pinned
// through a stand-in put in that field: a program that spawns a long-lived process, reports its pid
// and exits. That is the shape the grouping exists for. Under proc.RunInTurn the child is in its own
// process group and that group is reaped when the command is waited on, so the spawned process dies
// with it. Under cmd.Run there is no group and nothing to reap, and it runs on: RED.
func TestGholaTool_ExecuteReapsWhatTheChildLeftBehind(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("proc.InGroup is a no-op on Windows, so there is no group to reap and nothing to assert")
	}
	orig := privateHostResolver
	privateHostResolver = &sequenceResolver{answers: [][]net.IPAddr{{{IP: net.ParseIP("93.184.216.34")}}}}
	defer func() { privateHostResolver = orig }()

	// The stand-in ignores ghola's argv entirely; what it does with its own children is the whole
	// point. The spawned process gets the null device so it does not hold the captured stdout pipe
	// open and hang the parent's Wait.
	stand := filepath.Join(t.TempDir(), "ghola-standin")
	script := "#!/bin/sh\nsleep 60 </dev/null >/dev/null 2>&1 &\necho \"" + gholaGrandchildPrefix + "$!\"\n"
	if err := os.WriteFile(stand, []byte(script), 0o755); err != nil {
		t.Fatalf("write the stand-in binary: %v", err)
	}

	result, err := NewGholaTool(stand).Execute(context.Background(), `{"url":"https://example.com/"}`, nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	spawned := pidFromGholaOutput(result.Output)
	if spawned == 0 {
		t.Skipf("cannot run a stand-in binary on this host; output was %q", result.Output)
	}
	// A FAILING run is the run that leaves it alive, so this is the cleanup that matters.
	t.Cleanup(func() {
		if p, findErr := os.FindProcess(spawned); findErr == nil {
			_ = p.Kill()
		}
	})

	// Poll rather than sleep; a fixed wait is forbidden in this repo's tests.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !proc.IsAlive(spawned) {
			return
		}
	}
	t.Errorf("process %d outlived the ghola call that spawned it; the tool ran its child outside the "+
		"turn's process group, so nothing can ever reach what that child left behind", spawned)
}

func pidFromGholaOutput(out string) int {
	for _, line := range strings.Split(out, "\n") {
		rest, found := strings.CutPrefix(strings.TrimSpace(line), gholaGrandchildPrefix)
		if !found {
			continue
		}
		if pid, err := strconv.Atoi(rest); err == nil {
			return pid
		}
	}
	return 0
}

func TestGholaTool_ParameterSchemaIsJSON(t *testing.T) {
	var m map[string]any
	if err := json.Unmarshal(NewGholaTool("").ParameterSchema(), &m); err != nil {
		t.Fatal(err)
	}
}
