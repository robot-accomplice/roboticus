// Code organization: connect-or-launch CDP adoption, split from browser.go.
package browser

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

// cdpOwnerMarkerName is a file written into the browser's dedicated profile directory recording that
// THIS framework launched a Chrome on the configured CDP port. Its presence together with a live CDP
// endpoint on that port is how connect-or-launch confirms an already-serving endpoint is ours to adopt,
// rather than a stranger's browser we must not drive.
const cdpOwnerMarkerName = ".rbt-cdp-owner"

// cdpOwnerMarkerPath is the marker path inside the dedicated profile, or "" when no dedicated profile is
// configured (without one we never claim ownership and never adopt).
func (b *Browser) cdpOwnerMarkerPath() string {
	if b.cfg.ProfileDir == "" {
		return ""
	}
	return filepath.Join(b.cfg.ProfileDir, cdpOwnerMarkerName)
}

// writeCdpOwnerMarker records that we launched a Chrome on cfg.CDPPort (best-effort; a failure only means
// a future restart cannot adopt and will refuse a still-running orphan, the pre-existing behavior).
func (b *Browser) writeCdpOwnerMarker() {
	p := b.cdpOwnerMarkerPath()
	if p == "" {
		return
	}
	if err := os.WriteFile(p, []byte(fmt.Sprintf("%d", b.cfg.CDPPort)), 0o600); err != nil {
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
	return strings.TrimSpace(string(data)) == fmt.Sprintf("%d", b.cfg.CDPPort)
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
