package browser

import "testing"

// TestCdpOwnerMarker locks the adoption safety gate: connect-or-launch adopts an already-serving CDP
// endpoint ONLY when our ownership marker (written into our dedicated profile on launch) confirms we
// launched it on this exact port. No marker, a different port, or no dedicated profile means we do not
// claim ownership and refuse to adopt, so we never drive an unknown browser.
func TestCdpOwnerMarker(t *testing.T) {
	dir := t.TempDir()
	b := &Browser{cfg: BrowserConfig{ProfileDir: dir, CDPPort: 9222}}
	if b.ownsRunningCDPEndpoint() {
		t.Fatal("no marker yet: must not claim ownership")
	}
	b.writeCdpOwnerMarker()
	if !b.ownsRunningCDPEndpoint() {
		t.Fatal("after writing the marker on the same port: must claim ownership (adopt)")
	}
	// Same profile, different configured port: the running endpoint is not the one we recorded.
	bPort := &Browser{cfg: BrowserConfig{ProfileDir: dir, CDPPort: 9333}}
	if bPort.ownsRunningCDPEndpoint() {
		t.Error("marker records a different port: must not claim ownership")
	}
	// No dedicated profile: never adopt (cannot prove the endpoint is ours).
	bNoProfile := &Browser{cfg: BrowserConfig{CDPPort: 9222}}
	if bNoProfile.ownsRunningCDPEndpoint() {
		t.Error("no dedicated profile: must not claim ownership")
	}
	if bNoProfile.cdpOwnerMarkerPath() != "" {
		t.Error("no dedicated profile: marker path must be empty")
	}
}
