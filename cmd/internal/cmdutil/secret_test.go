package cmdutil

import (
	"bufio"
	"os"
	"strings"
	"testing"
)

// A setup flow reads plain answers and secrets from one stdin. The secret read must use the same
// scanner, or the scanner's buffer swallows the lines after it and the next prompt reads nothing.
func TestReadSecretLine_SharedScannerKeepsLineOrder(t *testing.T) {
	in := strings.NewReader("name\nsk-secret\nlast\n")
	scanner := bufio.NewScanner(in)

	var got []string
	for _, read := range []func() (string, error){
		func() (string, error) { scanner.Scan(); return scanner.Text(), nil },
		func() (string, error) { return ReadSecretLine(in, scanner) },
		func() (string, error) { scanner.Scan(); return scanner.Text(), nil },
	} {
		line, err := read()
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, line)
	}
	if strings.Join(got, ",") != "name,sk-secret,last" {
		t.Fatalf("lines = %q", got)
	}
}

func TestReadSecretLine_NoScannerReadsOneLine(t *testing.T) {
	got, err := ReadSecretLine(strings.NewReader("sk-secret\r\n"), nil)
	if err != nil || got != "sk-secret" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestReadSecretLine_EmptyInputIsEmptyNotError(t *testing.T) {
	got, err := ReadSecretLine(strings.NewReader(""), nil)
	if err != nil || got != "" {
		t.Fatalf("got %q, %v", got, err)
	}
}

// On a terminal the secret must not echo. A pty is not available in tests, so this pins the call that
// turns echo off (KOP-388).
func TestReadSecretLine_TerminalReadDoesNotEcho(t *testing.T) {
	src, err := os.ReadFile("secret.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "term.ReadPassword") {
		t.Fatal("secret.go does not read a terminal with term.ReadPassword")
	}
}
