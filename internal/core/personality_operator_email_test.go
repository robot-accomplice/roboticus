package core

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// The operator's own address reaches the prompt, so "send me" has an address that is not a guess
// from memory.
func TestFormatOperatorContext_NamesTheOperatorsOwnEmail(t *testing.T) {
	op := OperatorConfig{Identity: OperatorIdentity{Name: "Op", Emails: []OperatorEmail{{Address: "me@example.com", Label: "personal"}, {Address: "work@example.com", Label: "work"}}}}
	if got := FormatOperatorContext(op); !strings.Contains(got, "Operator's own email: me@example.com (personal), work@example.com (work)") {
		t.Fatalf("operator context = %q, want the operator's own email line", got)
	}
}

// An address without a label (or a label without an address) is a profile error, reported at boot,
// not an address the agent half knows.
func TestLoadOperatorConfig_EachEmailNeedsAddressAndLabel(t *testing.T) {
	for name, body := range map[string]string{
		"no label":   "[[identity.emails]]\naddress = \"me@example.com\"\n",
		"no address": "[[identity.emails]]\nlabel = \"work\"\n",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "OPERATOR.toml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOperatorConfig(dir, ""); err == nil || !strings.Contains(err.Error(), "address and label") {
			t.Errorf("%s: err = %v, want an error naming address and label", name, err)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "OPERATOR.toml"), []byte("[[identity.emails]]\naddress = \"me@example.com\"\nlabel = \"personal\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	op, err := LoadOperatorConfig(dir, "")
	if err != nil || len(op.Identity.Emails) != 1 || op.Identity.Emails[0].Label != "personal" {
		t.Fatalf("op = %+v, err = %v; want one labelled address", op.Identity.Emails, err)
	}
}

// KOP-390: a key written after a [table] header in TOML belongs to that table and was previously
// dropped silently (loyd 2026-11-18: OPERATOR.toml `context` placed under `[preferences]`).
// Boot must emit a WARN naming the file, table, and key.
func TestLoadOperatorConfig_WarnsOnMisplacedContextKey(t *testing.T) {
	dir := t.TempDir()
	body := "[identity]\nname = \"Op\"\n\n[preferences]\ncommunication_channels = [\"telegram\"]\ncontext = \"misplaced below preferences\"\n"
	opPath := filepath.Join(dir, "OPERATOR.toml")
	if err := os.WriteFile(opPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	prev := log.Logger
	log.Logger = zerolog.New(&buf).Level(zerolog.WarnLevel)
	t.Cleanup(func() { log.Logger = prev })

	op, err := LoadOperatorConfig(dir, "")
	if err != nil {
		t.Fatalf("LoadOperatorConfig returned unexpected error: %v", err)
	}
	if op.Context != "" {
		t.Fatalf("misplaced context should not populate top-level Context; got %q", op.Context)
	}
	logged := buf.String()
	jsonEscapedOpPath := strings.ReplaceAll(opPath, `\`, `\\`)
	for _, want := range []string{`"level":"warn"`, jsonEscapedOpPath, `"table":"preferences"`, `"key":"context"`} {
		if !strings.Contains(logged, want) {
			t.Errorf("expected WARN log containing %q, got: %s", want, logged)
		}
	}
}

// KOP-390: CheckPersonalityFiles reports every unknown or misplaced key across all four files
// and returns no findings when keys are valid and properly placed.
func TestCheckPersonalityFiles_ReportsMisplacedAndUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "OPERATOR.toml"), []byte("[preferences]\ncontext = \"wrong table\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "OS.toml"), []byte("bogus_top = \"hello\"\n[identity]\nname = \"Duncan\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "FIRMWARE.toml"), []byte("[[rules]]\nrule_type = \"must\"\nrule = \"be honest\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	findings, err := CheckPersonalityFiles(dir, "", "", "", "")
	if err != nil {
		t.Fatalf("CheckPersonalityFiles err = %v", err)
	}
	if len(findings) != 2 {
		t.Fatalf("got %d findings (%+v), want 2", len(findings), findings)
	}
	if findings[0].Table != "<top-level>" || findings[0].Key != "bogus_top" {
		t.Errorf("finding[0] = %+v, want <top-level> bogus_top", findings[0])
	}
	if findings[1].Table != "preferences" || findings[1].Key != "context" {
		t.Errorf("finding[1] = %+v, want preferences context", findings[1])
	}

	// Clean files produce zero findings.
	cleanDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cleanDir, "OPERATOR.toml"), []byte("context = \"top level\"\n[identity]\nname = \"Op\"\n[preferences]\ncommunication_channels = [\"email\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cleanFindings, err := CheckPersonalityFiles(cleanDir, "", "", "", "")
	if err != nil || len(cleanFindings) != 0 {
		t.Fatalf("clean workspace: findings=%+v err=%v, want none", cleanFindings, err)
	}
}
