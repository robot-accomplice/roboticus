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
	payload := []byte("abcdef1234567890  roboticus-linux-amd64\n")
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
	if err := os.WriteFile(tamperedPath, []byte("0000000000000000  roboticus-linux-amd64\n"), 0o644); err != nil {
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

func TestSignFile_RoundTripAndKeyRotation(t *testing.T) {
	dir := t.TempDir()
	sumsPath := filepath.Join(dir, "SHA256SUMS.txt")
	sigPath := filepath.Join(dir, "SHA256SUMS.txt.sig")
	if err := os.WriteFile(sumsPath, []byte("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa  roboticus-linux-amd64\n"), 0o600); err != nil {
		t.Fatalf("write sums: %v", err)
	}

	pub1, priv1, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key 1: %v", err)
	}
	pub2, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key 2: %v", err)
	}

	// Sign with 64-byte private key hex and verify PublicKeyHexFromPrivate matches.
	privHex := hex.EncodeToString(priv1)
	derivedPub, err := PublicKeyHexFromPrivate(privHex)
	if err != nil {
		t.Fatalf("PublicKeyHexFromPrivate: %v", err)
	}
	if derivedPub != hex.EncodeToString(pub1) {
		t.Fatalf("derived pubkey = %q, want %q", derivedPub, hex.EncodeToString(pub1))
	}
	if err := SignFile(sumsPath, sigPath, privHex); err != nil {
		t.Fatalf("SignFile(64-byte key): %v", err)
	}

	orig := PinnedReleasePublicKeyHex
	t.Cleanup(func() { PinnedReleasePublicKeyHex = orig })

	// Comma-separated pinned keys (new + old) allow zero-downtime key rotation.
	PinnedReleasePublicKeyHex = hex.EncodeToString(pub2) + "," + hex.EncodeToString(pub1)
	if err := VerifyChecksumFileSignatureIfPinned(sumsPath, sigPath); err != nil {
		t.Fatalf("expected signature from rotated key 1 to verify against [pub2, pub1], got: %v", err)
	}

	// Sign with 32-byte seed hex also round-trips cleanly.
	seedSigPath := filepath.Join(dir, "seed.sig")
	if err := SignFile(sumsPath, seedSigPath, hex.EncodeToString(priv1.Seed())); err != nil {
		t.Fatalf("SignFile(32-byte seed): %v", err)
	}
	if err := VerifyChecksumFileSignatureIfPinned(sumsPath, seedSigPath); err != nil {
		t.Fatalf("seed signature verification failed: %v", err)
	}
}
