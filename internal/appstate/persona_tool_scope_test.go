package appstate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

const scopedPersonaManifest = `[package]
name = "scoped-persona"
version = "1.0.0"

[profile]
agent_name = "Scout"

[[profile.tool_scope]]
name = "web_search"
tier = 2

[[profile.tool_scope]]
name = "send_email"
tier = 1
`

// A persona declares its tool scope in the manifest, each tool with a static tier.
func TestReadManifest_ParsesPersonaToolScope(t *testing.T) {
	m, err := ReadManifest(writeManifest(t, scopedPersonaManifest))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	want := []ScopedTool{{Name: "web_search", Tier: 2}, {Name: "send_email", Tier: 1}}
	if !reflect.DeepEqual(m.Profile.ToolScope, want) {
		t.Fatalf("tool_scope = %#v, want %#v", m.Profile.ToolScope, want)
	}
	if got := m.Profile.ToolScopeNames(); !reflect.DeepEqual(got, []string{"web_search", "send_email"}) {
		t.Fatalf("ToolScopeNames = %v", got)
	}
}

// A malformed scope refuses the manifest. Each case would otherwise produce a surface the
// author did not write: a tier below 1 has no defined rank, a blank name matches nothing,
// a duplicate name has two tiers, and an empty list would hand the persona no tools at all
// while looking like a deliberate choice.
func TestReadManifest_RejectsMalformedToolScope(t *testing.T) {
	head := "[package]\nname = \"p\"\nversion = \"1.0.0\"\n\n[profile]\n"
	cases := map[string]string{
		"tier zero":  "[[profile.tool_scope]]\nname = \"a\"\ntier = 0\n",
		"blank name": "[[profile.tool_scope]]\nname = \" \"\ntier = 1\n",
		"duplicate":  "[[profile.tool_scope]]\nname = \"a\"\ntier = 1\n[[profile.tool_scope]]\nname = \"a\"\ntier = 2\n",
		"empty list": "tool_scope = []\n",
	}
	for label, body := range cases {
		t.Run(label, func(t *testing.T) {
			if _, err := ReadManifest(writeManifest(t, head+body)); err == nil {
				t.Fatalf("%s must refuse the manifest", label)
			}
		})
	}
}

func writeScopedApp(t *testing.T, body string) string {
	t.Helper()
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "manifest.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return src
}

// A scope naming a tool that does not exist fails the install, the same way a subagent
// allow-list does, and leaves no half-made profile behind.
func TestInstallFromDir_UnknownScopedToolFailsTheLoad(t *testing.T) {
	root := t.TempDir()
	_, err := InstallFromDir(context.Background(), InstallOptions{
		SourceDir:        writeScopedApp(t, scopedPersonaManifest),
		ProfilesRoot:     root,
		ValidateToolName: onlyKnownTools("send_email"),
	})
	if err == nil || !strings.Contains(err.Error(), "web_search") {
		t.Fatalf("an unknown scoped tool must fail the load and name the tool, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "scoped-persona")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("a refused install must not create the profile dir (stat err %v)", statErr)
	}
}

// Without a validator a declared scope cannot be checked, so the install refuses it
// (fail closed) instead of trusting names nobody looked at.
func TestInstallFromDir_ScopeWithoutValidatorFailsClosed(t *testing.T) {
	_, err := InstallFromDir(context.Background(), InstallOptions{
		SourceDir:    writeScopedApp(t, scopedPersonaManifest),
		ProfilesRoot: t.TempDir(),
	})
	if !errors.Is(err, db.ErrNoToolNameValidator) {
		t.Fatalf("want ErrNoToolNameValidator, got %v", err)
	}
}

// The daemon reads the scope from the kept manifest at boot, as tier by tool name.
func TestLoadInstalledToolScope_ReadsKeptManifest(t *testing.T) {
	res, err := InstallFromDir(context.Background(), InstallOptions{
		SourceDir:        writeScopedApp(t, scopedPersonaManifest),
		ProfilesRoot:     t.TempDir(),
		ValidateToolName: onlyKnownTools("send_email", "web_search"),
	})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	cfg, err := core.LoadConfigFromFile(filepath.Join(res.ProfileDir, "roboticus.toml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	scope, err := LoadInstalledToolScope(&cfg)
	if err != nil {
		t.Fatalf("load scope: %v", err)
	}
	if want := map[string]int{"send_email": 1, "web_search": 2}; !reflect.DeepEqual(scope, want) {
		t.Fatalf("scope = %v, want %v", scope, want)
	}
}

// A persona that declares no scope, and a profile with no kept manifest, both return a
// nil scope, so the daemon keeps today's surface.
func TestLoadInstalledToolScope_NoScopeIsNil(t *testing.T) {
	cfg, _ := installSettingsApp(t)
	scope, err := LoadInstalledToolScope(cfg)
	if err != nil || scope != nil {
		t.Fatalf("manifest without scope: scope=%v err=%v, want nil nil", scope, err)
	}

	bare := core.DefaultConfig()
	bare.Database.Path = filepath.Join(t.TempDir(), "roboticus.db")
	scope, err = LoadInstalledToolScope(&bare)
	if err != nil || scope != nil {
		t.Fatalf("no manifest: scope=%v err=%v, want nil nil", scope, err)
	}
}
