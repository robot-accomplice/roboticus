// Code organization: connect-or-launch CDP adoption, split from browser.go.
package browser

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/rs/zerolog/log"
)

// cdpOwnerMarkerName is a file written into the browser's dedicated profile directory recording that
// THIS framework launched a Chrome on the configured CDP port. Its presence together with a live CDP
// endpoint on that port is how connect-or-launch confirms an already-serving endpoint is ours to adopt,
// rather than a stranger's browser we must not drive.
const cdpOwnerMarkerName = OwnerMarkerName

// OwnerMarkerName is the marker's filename, exported so a caller that needs to write or inspect
// one (the mechanic's tests, a support dump) names the same file the launcher does.
const OwnerMarkerName = ".rbt-cdp-owner"

// cdpOwnerMarkerPath is the marker path inside the dedicated profile, or "" when no dedicated profile is
// configured (without one we never claim ownership and never adopt).
func (b *Browser) cdpOwnerMarkerPath() string {
	if b.cfg.ProfileDir == "" {
		return ""
	}
	return filepath.Join(b.cfg.ProfileDir, cdpOwnerMarkerName)
}

// writeCdpOwnerMarker records that we launched a Chrome on cfg.CDPPort, and WHICH process it is
// (best-effort; a failure only means a future restart cannot adopt and will refuse a still-running
// orphan, the pre-existing behavior).
//
// pid is the spawned child's, captured at spawn. It is what lets the mechanic find a Chrome that
// outlived its daemon without probing ports and without killing whatever holds one.
func (b *Browser) writeCdpOwnerMarker(pid int, execPath string) {
	p := b.cdpOwnerMarkerPath()
	if p == "" {
		return
	}
	data, err := OwnerRecord{
		Port:       b.cfg.CDPPort,
		PID:        pid,
		ExecPath:   execPath,
		ProfileDir: b.cfg.ProfileDir,
		LaunchedAt: time.Now().UTC().Format(time.RFC3339),
	}.encode()
	if err != nil {
		log.Warn().Err(err).Msg("browser: could not encode CDP owner marker; a restart will not adopt this browser")
		return
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		log.Warn().Err(err).Msg("browser: could not write CDP owner marker; a restart will not adopt this browser")
	}
}

// ownsRunningCDPEndpoint reports whether an already-serving CDP endpoint is one this framework launched:
// our ownership marker exists in our dedicated profile and records the same port. This is the safety gate
// on adoption: without a dedicated profile or the marker we do not claim the endpoint and refuse to
// adopt, so we never drive an unknown browser. A stale marker is harmless: adoption is also gated on the
// endpoint actually responding, and a dead port re-spawns and overwrites the marker.
func (b *Browser) ownsRunningCDPEndpoint() bool {
	p := b.cdpOwnerMarkerPath()
	if p == "" {
		return false
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	rec, ok := parseOwnerRecord(data)
	return ok && rec.Port == b.cfg.CDPPort
}

// connectRunningCDP attaches the CDP WebSocket session to the first page target of an already-serving
// endpoint and enables the required domains. Shared by a fresh launch and an adoption; it does NOT spawn
// or kill any process, so the caller owns process lifecycle (a fresh launch kills its own process on a
// connect failure; an adoption leaves the browser running). Publishes running state only on success.
func (b *Browser) connectRunningCDP() error {
	target, err := FindPageTarget(b.cdpURL(""))
	if err != nil {
		return fmt.Errorf("find page target: %w", err)
	}
	if target.WebSocketDebuggerURL == "" {
		return fmt.Errorf("no debuggable page target")
	}
	timeout := time.Duration(b.cfg.TimeoutSeconds) * time.Second
	sess, err := ConnectCdp(context.Background(), target.WebSocketDebuggerURL, timeout)
	if err != nil {
		return fmt.Errorf("connect CDP session: %w", err)
	}
	b.setState(true, sess, "")
	ctx := context.Background()
	for _, domain := range []string{"Page.enable", "Runtime.enable", "Network.enable"} {
		if _, err := sess.SendCommand(ctx, domain, nil); err != nil {
			log.Warn().Err(err).Str("domain", domain).Msg("browser: failed to enable CDP domain")
		}
	}
	// Page.enable is what makes javascriptDialogOpening/downloadWillBegin arrive; wire the
	// handler that answers them so a modal never leaves the renderer blocked.
	b.setCurrentTargetID(target.ID)
	b.registerSessionEvents(ctx, sess)
	return nil
}

// readCdpOwnerRecord returns what the last launch recorded about the Chrome it started, in either
// marker format. ok=false means there is nothing readable to act on — which is the honest answer,
// not an empty record.
func (b *Browser) readCdpOwnerRecord() (OwnerRecord, bool) {
	p := b.cdpOwnerMarkerPath()
	if p == "" {
		return OwnerRecord{}, false
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return OwnerRecord{}, false
	}
	return parseOwnerRecord(data)
}
