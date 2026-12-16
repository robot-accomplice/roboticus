package agent

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSeedCheckCmd_ValidAndInvalidPacks(t *testing.T) {
	dir := t.TempDir()
	goodPath := filepath.Join(dir, "good.yaml")
	goodYAML := `
id: ops-playbook
version: "1.0.0"
author: Ops Team
trust: operator
facts:
  - key: deploy_day
    category: ops
    value: Production deploys run on Tuesdays.
questions:
  - question: When do production deploys run?
    expected: Tuesdays
`
	if err := os.WriteFile(goodPath, []byte(goodYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	seedCheckCmd.SetOut(&out)
	if err := seedCheckCmd.RunE(seedCheckCmd, []string{goodPath}); err != nil {
		t.Fatalf("seed check valid pack: %v", err)
	}
	if !strings.Contains(out.String(), "ops-playbook v1.0.0") || !strings.Contains(out.String(), "ops/deploy_day") {
		t.Fatalf("unexpected check output: %s", out.String())
	}

	badPath := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(badPath, []byte("id: bad\ntrust: invalid\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := seedCheckCmd.RunE(seedCheckCmd, []string{badPath}); err == nil {
		t.Fatal("expected error for invalid seed pack")
	}
}
