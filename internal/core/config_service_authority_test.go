package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The agent's set_config and the external API write with the default options. They must not
// change who may act without the operator: approvals, security, wallet or the API key. The
// dashboard settings may, after one confirmation; an agency change keeps its typed confirmation.
func TestConfigAuthority_SurfaceChangeNeedsAnOperatorSurface(t *testing.T) {
	setHome(t, t.TempDir())
	writeDefaultConfigForServiceTest(t)
	ctx := context.Background()

	for name, patch := range map[string]map[string]any{
		"approvals":      {"approvals": map[string]any{"blocked_tools": []any{}, "gated_tools": []any{"x"}}},
		"server.api_key": {"server": map[string]any{"api_key": "new-key"}},
		"wallet":         {"wallet": map[string]any{"rpc_url": "https://other.example/rpc"}},
	} {
		_, err := ApplyConfigPatchWithOptions(ctx, nil, patch, ConfigPatchOptions{})
		var authErr *AuthorityConfigChangeError
		if !errors.As(err, &authErr) || !authErr.Confirmable {
			t.Fatalf("%s: default options: err = %v, want a confirmable AuthorityConfigChangeError", name, err)
		}
		if _, err := ApplyConfigPatchWithOptions(ctx, nil, patch, ConfigPatchOptions{AllowAuthoritySurface: true}); err != nil {
			t.Fatalf("%s: AllowAuthoritySurface: %v", name, err)
		}
	}

	agency := map[string]any{"agency": map[string]any{"enabled": true}}
	_, err := ApplyConfigPatchWithOptions(ctx, nil, agency, ConfigPatchOptions{AllowAuthoritySurface: true})
	var authErr *AuthorityConfigChangeError
	if !errors.As(err, &authErr) || authErr.Confirmable {
		t.Fatalf("agency change with AllowAuthoritySurface: err = %v, want a non-confirmable refusal", err)
	}
}

// A raw write replaces the file: a key it leaves out takes its default. Read on top of the old file,
// a removed [approvals] gate would look unchanged and pass.
func TestConfigAuthority_RawWriteThatDropsAGateIsAChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(path, []byte("[approvals]\ngated_tools = [\"send_mail\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := WriteConfigRawToPathWithOptions(path, []byte("[agent]\nname = \"x\"\n"), ConfigPatchOptions{})
	var authErr *AuthorityConfigChangeError
	if !errors.As(err, &authErr) {
		t.Fatalf("dropping approvals.gated_tools: err = %v, want AuthorityConfigChangeError", err)
	}
}

// A config written back from a loaded one carries the loader's forms ("~" expanded). That is no
// change, so a whole-config rewrite (an OAuth token save) must still pass with default options.
func TestConfigAuthority_RewriteOfALoadedConfigIsNoChange(t *testing.T) {
	setHome(t, t.TempDir())
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(path, []byte("[security]\nallowed_paths = [\"~/notes\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatal(err)
	}
	content, err := MarshalTOML(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteConfigRawToPathWithOptions(path, content, ConfigPatchOptions{}); err != nil {
		t.Fatalf("rewrite of the loaded config: %v", err)
	}
}
