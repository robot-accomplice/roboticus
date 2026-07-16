package core

import (
	"os"
	"path/filepath"
	"testing"
)

// TestConfigComposition_DomainOwnedSectionsKeepTheirTOMLContract guards the H2 direction: domain
// packages own their config structs and core.Config COMPOSES them.
//
// The move is invisible to operators by design -- callers reach these through cfg.Security.X
// field access, never by naming the type -- but that is exactly what makes a regression here
// silent. If a section stops decoding, nothing fails loudly: the operator's setting just
// evaporates into a zero value, which for security.sandbox_required means confinement they
// asked for and did not get. So the TOML contract is pinned independently of the Go structure.
//
// Extend this as each further section moves out of core.
func TestConfigComposition_DomainOwnedSectionsKeepTheirTOMLContract(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(path, []byte(`
agent.id = "x"
agent.name = "y"

[security]
sandbox_required = true
trusted_sender_ids = ["operator-1"]

[security.filesystem]
workspace_only = true
deny_on_empty_allowlist = true
`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	// security.Config now lives in internal/security; the [security] section must still land in it.
	if !cfg.Security.SandboxRequired {
		t.Error("security.sandbox_required must decode into the composed security.Config")
	}
	if len(cfg.Security.TrustedSenderIDs) != 1 || cfg.Security.TrustedSenderIDs[0] != "operator-1" {
		t.Errorf("security.trusted_sender_ids must survive composition, got %v", cfg.Security.TrustedSenderIDs)
	}
	// The nested sub-section must decode through two package boundaries.
	if !cfg.Security.Filesystem.WorkspaceOnly {
		t.Error("security.filesystem.workspace_only must decode into security.FilesystemConfig")
	}
	// A method that moved with its type must still work off the composed field.
	if !cfg.Security.IsWorkspaceConfined() {
		t.Error("IsWorkspaceConfined moved to internal/security with its receiver and must still resolve")
	}
}
