package proc_test

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/proc"
)

// A child that must not see the daemon's secrets (an MCP server, KOP-313) is started from a
// scrubbed base env instead of os.Environ(). opts.Env still merges on top.
func TestProcess_BaseEnvReplacesParent(t *testing.T) {
	t.Setenv("PROC_PARENT_FIXTURE", "from-parent")
	opts := helper("echo-env")
	opts.Stdout = true
	opts.BaseEnv = []string{}
	opts.Env["PROC_CHILD_FIXTURE"] = "from-opts"
	p, err := proc.Start(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close() }()
	line, err := p.Stdout().ReadString('\n')
	if err != nil {
		t.Fatalf("read env line: %v", err)
	}
	if got := strings.TrimSpace(line); got != "|from-opts" {
		t.Fatalf("env = %q, want the parent var absent and the override present", got)
	}
}
