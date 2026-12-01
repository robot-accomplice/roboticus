package mcp

import (
	"slices"
	"testing"
)

// sandbox.env_passthrough reaches stdio MCP servers only through the manager. Without the option
// a server that needs GITHUB_TOKEN gets the bare allowlist (KOP-313).
func TestWithEnvPassthrough_SetsManagerPassthrough(t *testing.T) {
	m := NewConnectionManager(WithEnvPassthrough([]string{"GITHUB_TOKEN"}))
	if !slices.Equal(m.envPassthrough, []string{"GITHUB_TOKEN"}) {
		t.Fatalf("envPassthrough = %v, want [GITHUB_TOKEN]", m.envPassthrough)
	}
}
