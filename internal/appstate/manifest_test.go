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
