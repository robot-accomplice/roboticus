package update

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestVerifyFileSignature_ValidTamperedAndWrongKey(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	pubHex := hex.EncodeToString(pub)
	payload := []byte("abcdef1234567890  kopos-linux-amd64\n")
	sig := ed25519.Sign(priv, payload)

	dir := t.TempDir()
	sumsPath := filepath.Join(dir, "SHA256SUMS.txt")
	if err := os.WriteFile(sumsPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	// Hex-encoded signature verifies.
	hexSigPath := filepath.Join(dir, "SHA256SUMS.txt.hex.sig")
	if err := os.WriteFile(hexSigPath, []byte(hex.EncodeToString(sig)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyFileSignature(sumsPath, hexSigPath, pubHex); err != nil {
		t.Fatalf("valid hex signature rejected: %v", err)
	}

	// Base64-encoded signature verifies.
	b64SigPath := filepath.Join(dir, "SHA256SUMS.txt.b64.sig")
	if err := os.WriteFile(b64SigPath, []byte(base64.StdEncoding.EncodeToString(sig)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyFileSignature(sumsPath, b64SigPath, pubHex); err != nil {
		t.Fatalf("valid base64 signature rejected: %v", err)
	}

	// Tampered payload fails.
	tamperedPath := filepath.Join(dir, "SHA256SUMS.tampered.txt")
	if err := os.WriteFile(tamperedPath, []byte("0000000000000000  kopos-linux-amd64\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyFileSignature(tamperedPath, hexSigPath, pubHex); err == nil {
		t.Fatal("tampered SHA256SUMS.txt must fail signature verification")
	}

	// Wrong public key fails.
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := VerifyFileSignature(sumsPath, hexSigPath, hex.EncodeToString(otherPub)); err == nil {
		t.Fatal("wrong public key must fail signature verification")
	}
}

func TestVerifyChecksumFileSignatureIfPinned_EnforcesWhenPinned(t *testing.T) {
	orig := PinnedReleasePublicKeyHex
	t.Cleanup(func() { PinnedReleasePublicKeyHex = orig })

	// Unpinned dev build skips cleanly.
	PinnedReleasePublicKeyHex = ""
	if err := VerifyChecksumFileSignatureIfPinned("/nonexistent", ""); err != nil {
		t.Fatalf("unpinned dev build should skip signature check, got: %v", err)
	}

	// Pinned build refuses missing signature.
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	PinnedReleasePublicKeyHex = hex.EncodeToString(pub)
	if err := VerifyChecksumFileSignatureIfPinned("/nonexistent", ""); err == nil {
		t.Fatal("pinned build must refuse missing signature file")
	}
}
