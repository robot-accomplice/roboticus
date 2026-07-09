// Code organization: test file split by responsibility (~500-line cap).
package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---------- Registry: strict-mode permission enforcement ----------

func TestRegistry_StrictMode_RejectsUndeclaredPermission(t *testing.T) {
	reg := NewRegistry(nil, nil, PermissionPolicy{
		StrictMode: true,
		Allowed:    []string{"read"},
	})

	p := &testPlugin{
		name: "perm-plugin", version: "1.0.0",
		tools: []ToolDef{{Name: "tool1", Permissions: []string{"write"}}},
	}
	err := reg.Register(p)
	if err == nil {
		t.Fatal("expected rejection for undeclared permission")
	}
	if !strings.Contains(err.Error(), "undeclared permission") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestRegistry_StrictMode_AcceptsDeclaredPermission(t *testing.T) {
	reg := NewRegistry(nil, nil, PermissionPolicy{
		StrictMode: true,
		Allowed:    []string{"read", "write"},
	})

	p := &testPlugin{
		name: "perm-ok", version: "1.0.0",
		tools: []ToolDef{{Name: "tool1", Permissions: []string{"read"}}},
	}
	if err := reg.Register(p); err != nil {
		t.Fatalf("should accept declared permission: %v", err)
	}
}

func TestRegistry_StrictMode_CaseInsensitive(t *testing.T) {
	reg := NewRegistry(nil, nil, PermissionPolicy{
		StrictMode: true,
		Allowed:    []string{"READ"},
	})

	p := &testPlugin{
		name: "ci-plugin", version: "1.0.0",
		tools: []ToolDef{{Name: "t", Permissions: []string{"read"}}},
	}
	if err := reg.Register(p); err != nil {
		t.Fatalf("case-insensitive permission match failed: %v", err)
	}
}

// ---------- Registry: InitAll with failing plugins ----------

type failingPlugin struct {
	testPlugin
}

func (f *failingPlugin) Init() error { return errors.New("init boom") }

func TestRegistry_InitAll_PartialFailure(t *testing.T) {
	reg := NewRegistry(nil, nil, PermissionPolicy{})

	_ = reg.Register(&testPlugin{name: "good", version: "1.0.0"})
	_ = reg.Register(&failingPlugin{testPlugin{name: "bad", version: "1.0.0"}})

	errs := reg.InitAll()
	if len(errs) != 1 {
		t.Fatalf("expected 1 error, got %d", len(errs))
	}

	// Verify status: good=active, bad=error
	for _, info := range reg.List() {
		switch info.Name {
		case "good":
			if info.Status != StatusActive {
				t.Errorf("good plugin status = %s, want active", info.Status)
			}
		case "bad":
			if info.Status != StatusError {
				t.Errorf("bad plugin status = %s, want error", info.Status)
			}
		}
	}
}

// ---------- Registry: ExecuteTool on missing tool ----------

func TestRegistry_ExecuteTool_NotFound(t *testing.T) {
	reg := NewRegistry(nil, nil, PermissionPolicy{})
	_ = reg.Register(&testPlugin{name: "p1", version: "1.0.0"})
	reg.InitAll()

	_, err := reg.ExecuteTool(context.Background(), "nonexistent-tool", nil)
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected not-found error, got: %v", err)
	}
}

// ---------- Registry: AllTools skips non-active plugins ----------

func TestRegistry_AllTools_SkipsDisabled(t *testing.T) {
	reg := NewRegistry(nil, nil, PermissionPolicy{})
	_ = reg.Register(&testPlugin{
		name: "active-p", version: "1.0.0",
		tools: []ToolDef{{Name: "t1"}},
	})
	_ = reg.Register(&testPlugin{
		name: "disabled-p", version: "1.0.0",
		tools: []ToolDef{{Name: "t2"}},
	})
	reg.InitAll()
	_ = reg.Disable("disabled-p")

	tools := reg.AllTools()
	for _, tool := range tools {
		if tool.Name == "t2" {
			t.Error("disabled plugin tools should not appear in AllTools")
		}
	}
}

// ---------- Registry: name too long ----------

func TestRegistry_Register_NameTooLong(t *testing.T) {
	reg := NewRegistry(nil, nil, PermissionPolicy{})
	long := strings.Repeat("a", 129)
	err := reg.Register(&testPlugin{name: long, version: "1.0.0"})
	if err == nil {
		t.Error("name >128 chars should be rejected")
	}
}

// ---------- ScanDirectory ----------

func TestRegistry_ScanDirectory_Empty(t *testing.T) {
	reg := NewRegistry(nil, nil, PermissionPolicy{})
	n, err := reg.ScanDirectory("")
	if err != nil || n != 0 {
		t.Errorf("empty dir should return 0, nil; got %d, %v", n, err)
	}
}

func TestRegistry_ScanDirectory_FindsManifests(t *testing.T) {
	base := t.TempDir()

	// Create two plugin directories with manifests.
	for _, name := range []string{"alpha", "beta"} {
		dir := filepath.Join(base, name)
		_ = os.MkdirAll(dir, 0o755)
		content := fmt.Sprintf("name = %q\nversion = \"0.1.0\"\ndescription = \"test %s\"", name, name)
		_ = os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte(content), 0o644)
	}

	reg := NewRegistry(nil, nil, PermissionPolicy{})
	n, err := reg.ScanDirectory(base)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if n != 2 {
		t.Errorf("found %d plugins, want 2", n)
	}

	list := reg.List()
	if len(list) != 2 {
		t.Fatalf("registered %d, want 2", len(list))
	}
}

func TestRegistry_ScanDirectory_SkipsQuarantine(t *testing.T) {
	base := t.TempDir()

	// A live plugin at the top level.
	live := filepath.Join(base, "live")
	_ = os.MkdirAll(live, 0o755)
	_ = os.WriteFile(filepath.Join(live, "manifest.toml"), []byte("name = \"live\"\nversion = \"0.1.0\"\n"), 0o644)

	// A VALID manifest sitting inside the mechanic quarantine subtree — it WOULD
	// register if scanned. The scan must skip it so a plugin the mechanic quarantined
	// stays out of service, instead of re-registering (and, for a strict-blocked one,
	// re-failing) on every heartbeat.
	quar := filepath.Join(base, QuarantineSubdir, "claude-code")
	_ = os.MkdirAll(quar, 0o755)
	_ = os.WriteFile(filepath.Join(quar, "plugin.toml"), []byte("name = \"claude-code\"\nversion = \"0.1.0\"\n"), 0o644)

	reg := NewRegistry(nil, nil, PermissionPolicy{})
	n, err := reg.ScanDirectory(base)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if n != 1 {
		t.Errorf("registered %d plugins, want 1 (quarantined plugin must be skipped)", n)
	}
	names := map[string]bool{}
	for _, p := range reg.List() {
		names[p.Name] = true
	}
	if names["claude-code"] {
		t.Error("quarantined plugin was registered; scan must skip the quarantine subtree")
	}
	if !names["live"] {
		t.Error("live top-level plugin should be registered")
	}
}

func TestRegistry_ScanDirectory_YAMLManifest(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "yamlplugin")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "manifest.yaml"), []byte("name: yamlplugin\nversion: 1.0.0\n"), 0o644)

	reg := NewRegistry(nil, nil, PermissionPolicy{})
	n, err := reg.ScanDirectory(base)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("found %d, want 1", n)
	}
}

func TestRegistry_ScanDirectory_SkipsInvalidManifest(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "invalid")
	_ = os.MkdirAll(dir, 0o755)
	// Manifest with no name field.
	_ = os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte("version = \"1.0.0\"\n"), 0o644)

	reg := NewRegistry(nil, nil, PermissionPolicy{})
	n, _ := reg.ScanDirectory(base)
	if n != 0 {
		t.Errorf("should skip manifest without name, got %d", n)
	}
}

func TestRegistry_ScanDirectory_SkipsDenied(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "blocked")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte("name = \"blocked\"\nversion = \"1.0.0\"\n"), 0o644)

	reg := NewRegistry(nil, []string{"blocked"}, PermissionPolicy{})
	n, _ := reg.ScanDirectory(base)
	if n != 0 {
		t.Errorf("should skip denied plugin, got %d", n)
	}
}

func TestRegistry_ScanDirectory_NonexistentDir(t *testing.T) {
	reg := NewRegistry(nil, nil, PermissionPolicy{})
	_, err := reg.ScanDirectory("/nonexistent/path/that/does/not/exist")
	if err == nil {
		t.Error("expected error for nonexistent directory")
	}
}

func TestRegistry_ScanDirectory_IgnoresNonManifestFiles(t *testing.T) {
	base := t.TempDir()
	_ = os.WriteFile(filepath.Join(base, "readme.txt"), []byte("hello"), 0o644)
	_ = os.WriteFile(filepath.Join(base, "config.json"), []byte("{}"), 0o644)

	reg := NewRegistry(nil, nil, PermissionPolicy{})
	n, err := reg.ScanDirectory(base)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("should find 0 plugins, got %d", n)
	}
}

// ---------- ScanDirectory with .yml manifest ----------

func TestRegistry_ScanDirectory_YMLManifest(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "ymlplugin")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "manifest.yml"), []byte("name: ymlplugin\nversion: 1.0.0\n"), 0o644)

	reg := NewRegistry(nil, nil, PermissionPolicy{})
	n, err := reg.ScanDirectory(base)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("found %d, want 1", n)
	}
}

func TestRegistry_ScanDirectory_ParsesToolDefinitions(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "toolplugin")
	_ = os.MkdirAll(dir, 0o755)
	manifest := `
name = "toolplugin"
version = "1.0.0"
description = "plugin with tools"

[[tools]]
name = "echo"
description = "Echo text"
dangerous = false
parameters_schema = '{"type":"object","properties":{"text":{"type":"string"}}}'
`
	_ = os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte(strings.TrimSpace(manifest)), 0o644)

	reg := NewRegistry(nil, nil, PermissionPolicy{})
	n, err := reg.ScanDirectory(base)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("found %d plugins, want 1", n)
	}
	errs := reg.InitAll()
	if len(errs) != 0 {
		t.Fatalf("init errs = %v", errs)
	}

	tools := reg.AllTools()
	if len(tools) != 1 {
		t.Fatalf("AllTools length = %d, want 1", len(tools))
	}
	if tools[0].Name != "echo" {
		t.Fatalf("tool name = %q, want echo", tools[0].Name)
	}
	if tools[0].Description != "Echo text" {
		t.Fatalf("tool description = %q", tools[0].Description)
	}
}

func TestRegistry_LoadDirectory_ActivatesPlugin(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "loadme")
	_ = os.MkdirAll(dir, 0o755)
	manifest := `
name = "loadme"
version = "1.0.0"

[[tools]]
name = "ping"
description = "ping tool"
`
	_ = os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte(strings.TrimSpace(manifest)), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "ping"), []byte("#!/bin/sh\necho ok\n"), 0o755)

	reg := NewRegistry(nil, nil, PermissionPolicy{})
	info, err := reg.LoadDirectory(dir)
	if err != nil {
		t.Fatalf("LoadDirectory: %v", err)
	}
	if info.Name != "loadme" || info.Status != StatusActive {
		t.Fatalf("info = %+v, want active loadme", info)
	}
	tools := reg.AllTools()
	if len(tools) != 1 || tools[0].Name != "ping" {
		t.Fatalf("tools = %+v, want ping", tools)
	}
}

func TestRegistry_LoadDirectory_AppliesScriptExecutionPolicy(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "policy")
	_ = os.MkdirAll(dir, 0o755)
	manifest := `
name = "policy"
version = "1.0.0"

[[tools]]
name = "pycheck"
description = "python tool"
`
	_ = os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte(strings.TrimSpace(manifest)), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "pycheck.py"), []byte("#!/usr/bin/env python3\nprint('ok')\n"), 0o755)

	reg := NewRegistry(nil, nil, PermissionPolicy{
		AllowedInterpreters: []string{"bash"},
	})
	if _, err := reg.LoadDirectory(dir); err != nil {
		t.Fatalf("LoadDirectory: %v", err)
	}

	result, err := reg.ExecuteTool(context.Background(), "pycheck", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("ExecuteTool: %v", err)
	}
	if result.Success {
		t.Fatal("expected interpreter policy failure")
	}
	if !strings.Contains(result.Output, "interpreter validation failed") {
		t.Fatalf("output = %q, want interpreter validation failure", result.Output)
	}
}
