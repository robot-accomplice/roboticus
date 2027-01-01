package mechanic

import (
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
)

// TestValidateDefinitions_SurfacesUnsound proves the mechanic walks skill and
// plugin definitions and reports the unsound ones WITH a reason (the loader
// otherwise silently skips broken skills), while leaving sound ones unflagged.
func TestValidateDefinitions_SurfacesUnsound(t *testing.T) {
	tmp := t.TempDir()
	skillsDir := filepath.Join(tmp, "skills")
	pluginsDir := filepath.Join(tmp, "plugins")
	mustMkdir(t, skillsDir)
	mustMkdir(t, pluginsDir)

	// Skills: one sound, two unsound (no frontmatter; missing required name).
	mustWrite(t, filepath.Join(skillsDir, "good.md"), "---\nname: good\ndescription: a fine skill\n---\nbody")
	mustWrite(t, filepath.Join(skillsDir, "bad.md"), "no frontmatter at all")
	mustWrite(t, filepath.Join(skillsDir, "noname.md"), "---\ndescription: missing the name field\n---\nbody")

	// Plugins: one sound, one unsound (manifest missing required version).
	mustMkdir(t, filepath.Join(pluginsDir, "goodplugin"))
	mustWrite(t, filepath.Join(pluginsDir, "goodplugin", "manifest.toml"), "name = \"goodplugin\"\nversion = \"1.0.0\"\ndescription = \"ok\"\n")
	mustMkdir(t, filepath.Join(pluginsDir, "badplugin"))
	mustWrite(t, filepath.Join(pluginsDir, "badplugin", "manifest.toml"), "name = \"badplugin\"\n")

	cfg := &core.Config{}
	cfg.Skills.Directory = skillsDir
	cfg.Plugins.Dir = pluginsDir
	cfg.Database.Path = filepath.Join(tmp, "state.db") // grounds InstanceDir/apps registry (empty -> no app issues)

	issues, err := ValidateDefinitions(cfg)
	if err != nil {
		t.Fatalf("ValidateDefinitions: %v", err)
	}
	flagged := map[string]ValidationIssue{}
	for _, is := range issues {
		flagged[is.Name] = is
	}
	for _, want := range []string{"bad.md", "noname.md", "badplugin"} {
		if is, ok := flagged[want]; !ok {
			t.Errorf("expected %q flagged as unsound; got issues=%+v", want, issues)
		} else if is.Reason == "" {
			t.Errorf("%q flagged with empty reason", want)
		}
	}
	for _, sound := range []string{"good.md", "goodplugin"} {
		if _, ok := flagged[sound]; ok {
			t.Errorf("%q is sound but was flagged", sound)
		}
	}
}

func TestValidateDefinitions_AllSoundReturnsNone(t *testing.T) {
	tmp := t.TempDir()
	skillsDir := filepath.Join(tmp, "skills")
	mustMkdir(t, skillsDir)
	mustWrite(t, filepath.Join(skillsDir, "ok.md"), "---\nname: ok\ndescription: sound\n---\nbody")
	cfg := &core.Config{}
	cfg.Skills.Directory = skillsDir
	cfg.Database.Path = filepath.Join(tmp, "state.db")
	issues, err := ValidateDefinitions(cfg)
	if err != nil {
		t.Fatalf("ValidateDefinitions: %v", err)
	}
	if len(issues) != 0 {
		t.Fatalf("expected no issues for a sound install, got %+v", issues)
	}
}

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
