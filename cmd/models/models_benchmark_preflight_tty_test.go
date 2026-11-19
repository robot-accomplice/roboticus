package models

import (
	"os"
	"testing"
)

// /dev/null is a character device, so a Mode()&ModeCharDevice check calls it a terminal. A bench
// launched detached (nohup, `ssh -n`, launchd) gets /dev/null as stdin; the fault prompt then reads
// EOF, takes it as "no", and abandons the run (vince ea58e3ca…, arnold 44080b66…: status canceled,
// "the operator chose not to continue" with no operator present). Only a real TTY may prompt.
func TestFileIsTerminal_DevNullIsNotATerminal(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	defer func() { _ = f.Close() }()
	if fileIsTerminal(f) {
		t.Fatalf("%s reported as a terminal: a detached bench would prompt, read EOF, and abandon", os.DevNull)
	}
}

func TestFileIsTerminal_RegularFileIsNotATerminal(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if fileIsTerminal(f) {
		t.Fatal("regular file reported as a terminal")
	}
}
