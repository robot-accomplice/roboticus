package appstate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadManifest_ParsesTestedMetrics(t *testing.T) {
	p := filepath.Join(t.TempDir(), "manifest.toml")
	if err := os.WriteFile(p, []byte(`
[package]
name = "m"
[[tested]]
model = "ollama/qwen3:32b"
hardware = "M4 Max"
notes = "ok"
metrics = [
  { name = "gm_pass_rate", value = 0.93, unit = "ratio" },
  { name = "latency_p50", value = 1.5, unit = "s" },
]
`), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := ReadManifest(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Tested) != 1 || len(m.Tested[0].Metrics) != 2 {
		t.Fatalf("unexpected tested: %+v", m.Tested)
	}
	got := m.Tested[0]
	if got.Model != "ollama/qwen3:32b" || got.Hardware != "M4 Max" || got.Notes != "ok" {
		t.Errorf("identity fields lost: %+v", got)
	}
	if mt := got.Metrics[0]; mt.Name != "gm_pass_rate" || mt.Value != 0.93 || mt.Unit != "ratio" {
		t.Errorf("metric 0: %+v", mt)
	}
}

// A manifest key the engine does not know must refuse the manifest. Without
// this, a manifest that still uses a removed key (min_version,
// behavior_pass_rate) or a misspelled key loads, and the engine drops the value
// with no signal. For min_version, that silently disables the version check.
func TestReadManifest_RejectsUnknownKeys(t *testing.T) {
	cases := map[string]string{
		"old min_version": "[package]\nname = \"m\"\nmin_version = \"9.0.0\"\n",
		"old pass rate":   "[package]\nname = \"m\"\n[[tested]]\nmodel = \"x\"\nbehavior_pass_rate = 0.9\n",
		"misspelled key":  "[package]\nname = \"m\"\nmin_kopos_verison = \"9.0.0\"\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "manifest.toml")
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadManifest(p); err == nil {
				t.Fatal("ReadManifest accepted a manifest with an unknown key")
			}
		})
	}
}

// writeManifest writes body to a temp manifest.toml and returns its path.
func writeManifest(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "manifest.toml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadManifest_ParsesRequiredSettings(t *testing.T) {
	m, err := ReadManifest(writeManifest(t, `
[package]
name = "m"
[[settings]]
key = "linear.team_id"
type = "string"
description = "Linear team the PM manages"
feature = "linear_sync"
[[settings]]
key = "linear.api_key"
type = "secret"
description = "Linear API key"
feature = "linear_sync"
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Settings) != 2 {
		t.Fatalf("want 2 settings, got %+v", m.Settings)
	}
	if s := m.Settings[1]; s.Key != "linear.api_key" || s.Type != "secret" || s.Feature != "linear_sync" {
		t.Errorf("setting fields lost: %+v", s)
	}
}

// An app never ships a default. A default would let a feature run on a value the operator never
// chose, which is the exact failure the required-settings mechanism exists to prevent. The strict
// decode must refuse the key, and this test pins that.
func TestReadManifest_RejectsRequiredSettingDefault(t *testing.T) {
	_, err := ReadManifest(writeManifest(t, `
[package]
name = "m"
[[settings]]
key = "linear.team_id"
type = "string"
description = "d"
feature = "f"
default = "ENG"
`))
	if err == nil {
		t.Fatal("manifest with a settings default was accepted")
	}
}

func TestReadManifest_RejectsInvalidSettings(t *testing.T) {
	const head = "[package]\nname = \"m\"\n"
	cases := map[string]string{
		"duplicate key": head + "[[settings]]\nkey=\"a.b\"\ntype=\"string\"\ndescription=\"d\"\nfeature=\"f\"\n" +
			"[[settings]]\nkey=\"a.b\"\ntype=\"int\"\ndescription=\"d\"\nfeature=\"f\"\n",
		"unknown type":    head + "[[settings]]\nkey=\"a\"\ntype=\"float\"\ndescription=\"d\"\nfeature=\"f\"\n",
		"missing feature": head + "[[settings]]\nkey=\"a\"\ntype=\"string\"\ndescription=\"d\"\n",
		"missing desc":    head + "[[settings]]\nkey=\"a\"\ntype=\"string\"\nfeature=\"f\"\n",
		"bad key chars":   head + "[[settings]]\nkey=\"A b\"\ntype=\"string\"\ndescription=\"d\"\nfeature=\"f\"\n",
		"empty key":       head + "[[settings]]\ntype=\"string\"\ndescription=\"d\"\nfeature=\"f\"\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ReadManifest(writeManifest(t, body)); err == nil {
				t.Fatal("invalid settings declaration was accepted")
			}
		})
	}
}
