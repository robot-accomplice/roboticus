package update

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
)

// ChecksumSignatureAssetName is the detached Ed25519 signature file published
// alongside SHA256SUMS.txt in signed releases (KOP-427).
const ChecksumSignatureAssetName = "SHA256SUMS.txt.sig"

// PinnedReleasePublicKeyHex is one or more comma-separated hex-encoded 32-byte
// Ed25519 public keys pinned into release binaries via -ldflags
// "-X roboticus/internal/update.PinnedReleasePublicKeyHex=<64-hex>[,<old-64-hex>]".
// Multiple comma-separated keys support zero-downtime key rotation: verification
// succeeds if any pinned key validates SHA256SUMS.txt.sig.
// When non-empty, roboticus update refuses any release whose SHA256SUMS.txt does
// not carry a valid detached signature from a pinned key (KOP-427).
var PinnedReleasePublicKeyHex = ""

// SignFile signs the raw bytes of filePath with a hex-encoded Ed25519 private
// key (either 64-byte full private key or 32-byte seed) and writes the
// hex-encoded 64-byte detached signature to outSigPath (KOP-427).
func SignFile(filePath, outSigPath, privKeyHex string) error {
	priv, err := parsePrivateKeyHex(privKeyHex)
	if err != nil {
		return err
	}
	payload, err := os.ReadFile(filePath)
	if err != nil {
		return fmt.Errorf("read file to sign %s: %w", filePath, err)
	}
	sig := ed25519.Sign(priv, payload)
	if err := os.WriteFile(outSigPath, []byte(hex.EncodeToString(sig)+"\n"), 0o644); err != nil {
		return fmt.Errorf("write signature %s: %w", outSigPath, err)
	}
	return nil
}

// PublicKeyHexFromPrivate derives the hex-encoded 32-byte Ed25519 public key
// from a hex-encoded 64-byte private key or 32-byte seed.
func PublicKeyHexFromPrivate(privKeyHex string) (string, error) {
	priv, err := parsePrivateKeyHex(privKeyHex)
	if err != nil {
		return "", err
	}
	pub := priv.Public().(ed25519.PublicKey)
	return hex.EncodeToString(pub), nil
}

func parsePrivateKeyHex(privKeyHex string) (ed25519.PrivateKey, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(privKeyHex))
	if err != nil {
		return nil, fmt.Errorf("decode Ed25519 private key hex: %w", err)
	}
	switch len(raw) {
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(raw), nil
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	default:
		return nil, fmt.Errorf("invalid Ed25519 private key length %d (expected %d seed bytes or %d key bytes)",
			len(raw), ed25519.SeedSize, ed25519.PrivateKeySize)
	}
}

// VerifyFileSignature verifies a detached Ed25519 signature (hex or standard
// base64 encoded) in sigPath over the raw bytes of filePath using pubKeyHex.
func VerifyFileSignature(filePath, sigPath, pubKeyHex string) error {
	pubKeyHex = strings.TrimSpace(pubKeyHex)
	pubBytes, err := hex.DecodeString(pubKeyHex)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return fmt.Errorf("invalid pinned release public key (expected %d hex bytes)", ed25519.PublicKeySize)
	}
	payload, err := os.ReadFile(filePath)
	if err != nil {
		return fmt.Errorf("read signed file %s: %w", filePath, err)
	}
	rawSig, err := os.ReadFile(sigPath)
	if err != nil {
		return fmt.Errorf("read signature file %s: %w", sigPath, err)
	}
	sigBytes, err := decodeSignature(strings.TrimSpace(string(rawSig)))
	if err != nil {
		return fmt.Errorf("decode signature %s: %w", sigPath, err)
	}
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), payload, sigBytes) {
		return fmt.Errorf("invalid Ed25519 signature on %s", filePath)
	}
	return nil
}

// VerifyChecksumFileSignatureIfPinned enforces signature verification whenever
// the binary was built with one or more pinned release public keys. Dev builds
// without a pinned key return nil so local development remains unblocked.
func VerifyChecksumFileSignatureIfPinned(checksumPath, sigPath string) error {
	rawKeys := strings.TrimSpace(PinnedReleasePublicKeyHex)
	if rawKeys == "" {
		return nil
	}
	if strings.TrimSpace(sigPath) == "" {
		return fmt.Errorf("missing %s (pinned release key requires signed checksums)", ChecksumSignatureAssetName)
	}
	var keys []string
	for _, part := range strings.Split(rawKeys, ",") {
		k := strings.TrimSpace(part)
		if k != "" {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return fmt.Errorf("invalid pinned release public key list")
	}
	var lastErr error
	for _, k := range keys {
		if err := VerifyFileSignature(checksumPath, sigPath, k); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	return lastErr
}

func decodeSignature(s string) ([]byte, error) {
	if b, err := hex.DecodeString(s); err == nil && len(b) == ed25519.SignatureSize {
		return b, nil
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) == ed25519.SignatureSize {
		return b, nil
	}
	return nil, fmt.Errorf("signature must be %d bytes in hex or base64", ed25519.SignatureSize)
}
