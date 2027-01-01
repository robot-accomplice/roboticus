// Code organization: test file split by responsibility (~500-line cap).
package api

import (
	"context"
	"roboticus/internal/testutil"
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/pipeline"
)

type recordingRunner struct {
	cfg     pipeline.Config
	input   pipeline.Input
	outcome *pipeline.Outcome
}

func (r *recordingRunner) Run(_ context.Context, cfg pipeline.Config, input pipeline.Input) (*pipeline.Outcome, error) {
	r.cfg = cfg
	r.input = input
	return r.outcome, nil
}

func writeDefaultConfigForWSControlTest(t *testing.T) {
	t.Helper()
	tmp := t.TempDir()
	testutil.SetHome(t, tmp)
	path := core.ConfigFilePath()
	writeDefaultConfigAtPathForWSControlTest(t, path)
}

func writeDefaultConfigAtPathForWSControlTest(t *testing.T, path string) {
	t.Helper()
	cfg := core.DefaultConfig()
	body, err := core.MarshalTOML(&cfg)
	if err != nil {
		t.Fatalf("marshal default config: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
}
