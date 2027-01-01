package configcmd

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

const operatorConfigFixture = "[agent]\nname = \"hand-tuned\"\n\n[security]\nallowed_paths = [\"/etc\"]\n"

// A first run must stay frictionless: no config, no prompt, no ceremony.
func TestConfirmConfigReplacement_FirstRunDoesNotPrompt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	// Empty stdin: if this prompted, Scan() returns false and it would report cancellation.
	if err := confirmConfigReplacement(bufio.NewScanner(strings.NewReader("")), path, false, true); err != nil {
		t.Fatalf("first run must not prompt or fail, got: %v", err)
	}
}

// The defect: `setup` re-run on a configured install REPLACED a hand-tuned config with a fresh
// minimal one -- no existence check, no prompt, no backup, unrecoverable. Answering anything but
// yes must leave the config exactly as it was.
func TestConfirmConfigReplacement_DeclineLeavesConfigUntouched(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")
	if err := os.WriteFile(path, []byte(operatorConfigFixture), core.ConfigFilePerm); err != nil {
		t.Fatal(err)
	}

	for _, answer := range []string{"n\n", "\n", "no\n", ""} {
		err := confirmConfigReplacement(bufio.NewScanner(strings.NewReader(answer)), path, false, true)
		if err == nil {
			t.Fatalf("answer %q: expected setup to abort, but it would have replaced the config", answer)
		}
		if !strings.Contains(err.Error(), "left unchanged") {
			t.Errorf("answer %q: error should say the config was left unchanged, got: %v", answer, err)
		}
		got, rerr := os.ReadFile(path)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if string(got) != operatorConfigFixture {
			t.Fatalf("answer %q: config was modified", answer)
		}
	}
}

// A pipe/CI/provisioning run reaches the same RunE with no human to answer. It must be REFUSED,
// not defaulted through: a prompt on non-interactive stdin reads EOF and would silently proceed,
// turning the guard into no guard. The message must name the way forward.
func TestConfirmConfigReplacement_NonInteractiveRefusesAndNamesForce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")
	if err := os.WriteFile(path, []byte(operatorConfigFixture), core.ConfigFilePerm); err != nil {
		t.Fatal(err)
	}
	err := confirmConfigReplacement(bufio.NewScanner(strings.NewReader("y\n")), path, false, false)
	if err == nil {
		t.Fatal("non-interactive setup must refuse to replace an existing config")
	}
	if !strings.Contains(err.Error(), "--force") {
		t.Errorf("refusal must name --force so the operator knows how to proceed, got: %v", err)
	}
	if !strings.Contains(err.Error(), "config set") {
		t.Errorf("refusal should point at `config set` for changing one setting, got: %v", err)
	}
}

// --force is the explicit opt-in, and it must still be RECOVERABLE: the write goes through the
// canonical writer with BackupExisting, so the replaced config is snapshotted first.
func TestSetupWrite_ForceReplacesButBacksUpFirst(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	dir := core.ConfigDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "roboticus.toml")
	if err := os.WriteFile(path, []byte(operatorConfigFixture), core.ConfigFilePerm); err != nil {
		t.Fatal(err)
	}

	if err := confirmConfigReplacement(bufio.NewScanner(strings.NewReader("")), path, true, false); err != nil {
		t.Fatalf("--force must proceed, got: %v", err)
	}
	replacement := "[agent]\nname = \"fresh\"\n"
	if _, err := core.WriteConfigRawToPathWithOptions(path, []byte(replacement),
		core.ConfigPatchOptions{BackupExisting: true, AllowAuthoritySurface: true}); err != nil {
		t.Fatalf("write: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != replacement {
		t.Errorf("--force should have replaced the config, got %q", got)
	}

	// The whole point of BackupExisting: the replaced config is still recoverable somewhere.
	var found bool
	err = filepath.Walk(home, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil // a walk error on one entry must not fail the search
		}
		if b, rerr := os.ReadFile(p); rerr == nil && string(b) == operatorConfigFixture {
			found = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Error("no backup of the replaced config exists anywhere under home: the overwrite is " +
			"UNRECOVERABLE, which is the defect this guards")
	}
}
