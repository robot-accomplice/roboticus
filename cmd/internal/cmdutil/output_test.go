package cmdutil

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"

	"roboticus/cmd/internal/testhelp"
	"roboticus/internal/core"
)

func TestOutputTableUsesSharedHumanTableGrammar(t *testing.T) {
	restore := captureStdout(t)
	testhelp.SetViper(t, "json", false)
	testhelp.SetViper(t, "quiet", false)
	testhelp.SetViper(t, "color", "never")

	OutputTable([]string{"Name", "State"}, [][]string{{"telegram", "enabled"}})

	out := restore()
	for _, required := range []string{"Name", "State", core.CLIRuleChar, "telegram", "enabled"} {
		if !strings.Contains(out, required) {
			t.Fatalf("output table missing %q:\n%s", required, out)
		}
	}
}

func TestConfirmDangerousActionRequiresTypedToken(t *testing.T) {
	var out bytes.Buffer
	confirmed, err := ConfirmDangerousAction(strings.NewReader("YES\n"), &out, PlainCLITheme(), DangerousConfirmation{
		Action:       "Reset runtime data",
		Target:       "/tmp/roboticus.db",
		Impact:       "Permanently deletes data.",
		BypassFlag:   "--yes",
		ConfirmToken: "YES",
	})
	if err != nil {
		t.Fatalf("confirm dangerous action: %v", err)
	}
	if !confirmed {
		t.Fatal("typed token did not confirm action")
	}
	text := out.String()
	for _, want := range []string{"Dangerous operation", "Action", "Target", "Impact", "Bypass", "Type YES to continue"} {
		if !strings.Contains(text, want) {
			t.Fatalf("confirmation output missing %q:\n%s", want, text)
		}
	}
}

func TestConfirmDangerousActionRejectsNonMatchingToken(t *testing.T) {
	var out bytes.Buffer
	confirmed, err := ConfirmDangerousAction(strings.NewReader("yes\n"), &out, PlainCLITheme(), DangerousConfirmation{
		Action:       "Reset runtime data",
		ConfirmToken: "YES",
	})
	if err != nil {
		t.Fatalf("confirm dangerous action: %v", err)
	}
	if confirmed {
		t.Fatal("lowercase token should not confirm broad destructive action")
	}
}

func captureStdout(t *testing.T) func() string {
	t.Helper()
	original := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe stdout: %v", err)
	}
	os.Stdout = writer
	return func() string {
		t.Helper()
		_ = writer.Close()
		os.Stdout = original
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, reader)
		_ = reader.Close()
		return buf.String()
	}
}
