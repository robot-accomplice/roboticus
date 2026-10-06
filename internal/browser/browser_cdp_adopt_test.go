package browser

import (
	"os"
	"testing"
)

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
	b.writeCdpOwnerMarker(4242, "/usr/bin/chrome")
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

	// The marker now carries WHICH process it is, which is what lets a later cleanup act on an
	// exact PID instead of on whatever holds the port.
	rec, ok := b.readCdpOwnerRecord()
	if !ok {
		t.Fatal("the marker we just wrote must parse")
	}
	if rec.PID != 4242 || rec.Port != 9222 || rec.ProfileDir != dir {
		t.Errorf("marker = %+v, want pid 4242 on port 9222 in %q", rec, dir)
	}
}

// A marker written before the record format existed is a BARE PORT NUMBER, and every already
// installed instance has one on disk right now. Failing to parse it would silently disable
// adoption on upgrade: the browser would refuse its own running Chrome and the operator would lose
// the logged-in session that adoption exists to preserve.
func TestCdpOwnerMarker_LegacyBarePortStillAdopts(t *testing.T) {
	dir := t.TempDir()
	b := &Browser{cfg: BrowserConfig{ProfileDir: dir, CDPPort: 9222}}
	if err := os.WriteFile(b.cdpOwnerMarkerPath(), []byte("9222"), 0o600); err != nil {
		t.Fatalf("write legacy marker: %v", err)
	}
	if !b.ownsRunningCDPEndpoint() {
		t.Fatal("a legacy bare-port marker on the same port must still claim ownership")
	}
	rec, ok := b.readCdpOwnerRecord()
	if !ok || rec.Port != 9222 {
		t.Fatalf("legacy marker must parse as a port; got %+v ok=%v", rec, ok)
	}
	if rec.PID != 0 {
		t.Errorf("a legacy marker knows no PID; got %d. Zero must mean UNKNOWN, never 'no process'", rec.PID)
	}
	// A different port must still be refused, legacy format or not.
	bPort := &Browser{cfg: BrowserConfig{ProfileDir: dir, CDPPort: 9333}}
	if bPort.ownsRunningCDPEndpoint() {
		t.Error("legacy marker records a different port: must not claim ownership")
	}
}

// A corrupt or truncated marker must be refused rather than parsed into a zero record: adopting on
// a marker we cannot read means driving a browser we cannot prove is ours.
func TestCdpOwnerMarker_UnreadableMarkerIsNotOwnership(t *testing.T) {
	dir := t.TempDir()
	b := &Browser{cfg: BrowserConfig{ProfileDir: dir, CDPPort: 9222}}
	for _, junk := range []string{"", "   ", "{", "not-a-port", `{"pid":17}`} {
		if err := os.WriteFile(b.cdpOwnerMarkerPath(), []byte(junk), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		if b.ownsRunningCDPEndpoint() {
			t.Errorf("marker %q is unreadable: must not claim ownership", junk)
		}
	}
}
