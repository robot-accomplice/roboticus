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
