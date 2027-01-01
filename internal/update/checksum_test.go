package update

import (
	"os"
	"path/filepath"
	"testing"
)

func TestVerifyChecksum_MatchAndMismatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	// SHA256("hello")
	const good = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if err := VerifyChecksum(path, good); err != nil {
		t.Errorf("matching checksum should pass: %v", err)
	}
	if err := VerifyChecksum(path, "00"+good[2:]); err == nil {
		t.Error("mismatched checksum must fail")
	}
}

func TestParseChecksumFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "SHA256SUMS.txt")
	if err := os.WriteFile(path, []byte("abc123  roboticus\n\ndef456 other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := ParseChecksumFile(path)
	if err != nil {
		t.Fatalf("ParseChecksumFile: %v", err)
	}
	if m["roboticus"] != "abc123" || m["other"] != "def456" {
		t.Errorf("parsed = %v", m)
	}
}
