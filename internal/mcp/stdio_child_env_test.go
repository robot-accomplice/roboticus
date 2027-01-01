package mcp

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"
)

// An MCP server is third-party code that runs for the whole daemon lifetime. It used to inherit
// the daemon env, ROBOTICUS_MASTER_KEY included (KOP-313). The child prints its env to stderr and
// exits, and the startup diagnostic carries that stderr back.
func TestConnectStdio_ChildEnvIsScrubbed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
	t.Setenv("ROBOTICUS_MASTER_KEY", "master-fixture")
	t.Setenv("GITHUB_TOKEN", "ghp-fixture")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := ConnectStdio(ctx, "env-probe", "/bin/sh", []string{"-c", "env >&2; exit 1"},
		map[string]string{"SERVER_SETTING": "configured"}, []string{"GITHUB_TOKEN"}, nil)
	if err == nil {
		t.Fatal("the probe child exits at once; ConnectStdio must fail")
	}
	msg := err.Error()
	if strings.Contains(msg, "master-fixture") {
		t.Fatalf("ROBOTICUS_MASTER_KEY reached the MCP child:\n%s", msg)
	}
	for _, want := range []string{"GITHUB_TOKEN=ghp-fixture", "SERVER_SETTING=configured"} {
		if !strings.Contains(msg, want) {
			t.Errorf("%s missing from the MCP child env:\n%s", want, msg)
		}
	}
}
