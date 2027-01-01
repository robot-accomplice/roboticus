package updatecmd

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/update"
)

func TestDownloadAndVerifyReleaseChecksums_EnforcesPinnedSignature(t *testing.T) {
	sumsBody := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef  roboticus-linux-amd64\n"
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	dir := t.TempDir()
	sumsPath := filepath.Join(dir, "SHA256SUMS.txt")
	sigPath := filepath.Join(dir, "SHA256SUMS.txt.sig")
	if err := os.WriteFile(sumsPath, []byte(sumsBody), 0o600); err != nil {
		t.Fatalf("write sums: %v", err)
	}
	if err := update.SignFile(sumsPath, sigPath, hex.EncodeToString(priv)); err != nil {
		t.Fatalf("SignFile: %v", err)
	}
	validSig, err := os.ReadFile(sigPath)
	if err != nil {
		t.Fatalf("read sig: %v", err)
	}

	var serveSig []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SHA256SUMS.txt":
			_, _ = w.Write([]byte(sumsBody))
		case "/SHA256SUMS.txt.sig":
			_, _ = w.Write(serveSig)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origKey := update.PinnedReleasePublicKeyHex
	t.Cleanup(func() { update.PinnedReleasePublicKeyHex = origKey })
	update.PinnedReleasePublicKeyHex = hex.EncodeToString(pub)

	// 1. Missing signature asset fails closed when pinned.
	relUnsigned := LatestRelease{
		TagName: "v1.8.0",
		Assets: []ReleaseAsset{
			{Name: "SHA256SUMS.txt", BrowserDownloadURL: srv.URL + "/SHA256SUMS.txt"},
		},
	}
	if _, err := downloadAndVerifyReleaseChecksums(context.Background(), relUnsigned, false); err == nil || !strings.Contains(err.Error(), update.ChecksumSignatureAssetName) {
		t.Fatalf("expected missing signature error, got: %v", err)
	}

	// 2. Tampered signature fails closed.
	serveSig = []byte(strings.Repeat("00", ed25519.SignatureSize))
	relSigned := LatestRelease{
		TagName: "v1.8.0",
		Assets: []ReleaseAsset{
			{Name: "SHA256SUMS.txt", BrowserDownloadURL: srv.URL + "/SHA256SUMS.txt"},
			{Name: update.ChecksumSignatureAssetName, BrowserDownloadURL: srv.URL + "/SHA256SUMS.txt.sig"},
		},
	}
	if _, err := downloadAndVerifyReleaseChecksums(context.Background(), relSigned, false); err == nil || !strings.Contains(err.Error(), "signature verification failed") {
		t.Fatalf("expected signature verification failure on tampered sig, got: %v", err)
	}

	// 3. Valid signature succeeds and returns parsed checksums.
	serveSig = validSig
	checksums, err := downloadAndVerifyReleaseChecksums(context.Background(), relSigned, false)
	if err != nil {
		t.Fatalf("expected valid signed checksums to pass, got: %v", err)
	}
	if checksums["roboticus-linux-amd64"] != "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" {
		t.Fatalf("unexpected checksum map: %+v", checksums)
	}
}
