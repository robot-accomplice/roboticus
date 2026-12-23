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

// PinnedReleasePublicKeyHex is the hex-encoded 32-byte Ed25519 public key
// pinned into release binaries via -ldflags
// "-X kopos/internal/update.PinnedReleasePublicKeyHex=<64-hex>".
// When non-empty, kopos update refuses any release whose SHA256SUMS.txt does
// not carry a valid detached signature from this key (KOP-427).
var PinnedReleasePublicKeyHex = ""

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
// the binary was built with a pinned release public key. Dev builds without a
// pinned key return nil so local development remains unblocked.
func VerifyChecksumFileSignatureIfPinned(checksumPath, sigPath string) error {
	key := strings.TrimSpace(PinnedReleasePublicKeyHex)
	if key == "" {
		return nil
	}
	if strings.TrimSpace(sigPath) == "" {
		return fmt.Errorf("missing %s (pinned release key requires signed checksums)", ChecksumSignatureAssetName)
	}
	return VerifyFileSignature(checksumPath, sigPath, key)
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
