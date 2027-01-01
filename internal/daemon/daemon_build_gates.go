// Code organization: approval-gate resolution and boot-time ungated-surface
// advisories split from daemon_build.go (~500-line cap, KOP-45).
package daemon

import (
	"slices"

	"github.com/rs/zerolog/log"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

// effectiveGatedTools is the operator's gated_tools list plus the browser tools the swarm
// voted to default-gate. Currently: browser_evaluate (arbitrary in-page JavaScript, which is
// RCE-equivalent and cannot be defended by a local model against prompt injection) requires
// operator approval by default whenever the browser runtime is enabled — even if the operator
// did not list it. browser_click/type are intentionally NOT auto-gated (validated, selector-
// bound, and auto-gating them causes approval fatigue that itself degrades security); they stay
// on the authority engine plus optional gated_tools. This does NOT enable approvals: with
// approvals disabled the gate is a no-op, matching the "advise, not parent" posture.
func effectiveGatedTools(cfg *core.Config) []string {
	gated := append([]string(nil), cfg.Approvals.GatedTools...)
	if cfg.Browser.Enabled {
		name := (&agenttools.BrowserEvaluateTool{}).Name()
		if !slices.Contains(gated, name) {
			gated = append(gated, name)
		}
		warnUngatedBrowserEvaluate(cfg, name)
	}
	if cfg.Camera.Enabled {
		// camera_capture drives the physical camera. Its RiskDangerous declaration reaches the
		// authority engine, but the authority engine is a per-turn level, not a live per-call
		// gesture: without an explicit gate an already-elevated turn (or an injection-steered one)
		// takes a photo with no operator confirmation. The tool no longer papers over that by
		// hardcoding granted consent; it submits granted only when an enabled gate actually confirmed
		// THIS call, so camera.require_consent can still block an unconfirmed capture. Auto-gate it,
		// like browser_evaluate, so reaching Execute means the operator approved this specific capture
		// and that approval IS the consent.
		name := (&agenttools.CameraCaptureTool{}).Name()
		if !slices.Contains(gated, name) {
			gated = append(gated, name)
		}
		warnUngatedCamera(cfg, name)
	}
	if cfg != nil && cfg.Approvals.Enabled && !slices.Contains(gated, "set_config") {
		gated = append(gated, "set_config")
	}
	return appendChannelSendGatedTools(cfg, appendSlackGatedTools(cfg, appendCalendarGatedTools(cfg, gated)))
}

// warnUngatedBrowserEvaluate tells the operator, at boot, when the auto-gate they are relying on is
// not actually in force.
//
// The architecture data described this mitigation unconditionally -- "browser_evaluate is
// default-gated as RCE-equivalent whenever the browser runtime is enabled" -- and omitted the
// approvals.enabled precondition (KOP-108 (#342)). That data is not a README: it is the substrate the agent
// reads to answer questions about itself, so an operator asking "is browser_evaluate gated?" was
// told yes while an RCE-equivalent tool ran like any other. A doc that overstates a safety property
// on an RCE-equivalent surface is a safety defect, not a documentation one.
//
// The claims are corrected. This is the other half: the operator running the affected configuration
// should learn it from their own daemon, not from reading the source. It ADVISES and does not
// restrict -- forcing approvals on because we disapprove of the combination would be parenting, and
// the operator turned them off deliberately.
func warnUngatedBrowserEvaluate(cfg *core.Config, toolName string) {
	if cfg.Approvals.Enabled {
		return
	}
	const msg = "browser_evaluate runs arbitrary in-page JavaScript (RCE-equivalent) and is in the gated set, but approvals.enabled=false so gating does not block it: it will execute on request with a warning. Set approvals.enabled=true to make the gate effective, or disable the browser runtime."
	bootAdvisory(msg, func() {
		log.Warn().
			Str("tool", toolName).
			Bool("browser_enabled", true).
			Bool("approvals_enabled", false).
			Msg(msg)
	})
}

// warnUngatedCamera tells the operator, at boot, that the camera_capture auto-gate they may be
// relying on for per-capture consent is not actually in force when approvals.enabled=false.
//
// It is the camera analogue of warnUngatedBrowserEvaluate: with approvals.enabled=false the gate is
// a no-op, so camera_capture executes on request without an interactive per-capture confirmation. The
// tool then submits UNCONFIRMED consent (never a hardcoded grant), so camera.require_consent stays the
// live hard gate that blocks the capture. It ADVISES and does not restrict, matching the
// advise-not-parent posture; the operator may have disabled approvals deliberately.
func warnUngatedCamera(cfg *core.Config, toolName string) {
	if cfg.Approvals.Enabled {
		return
	}
	const msg = "camera_capture drives the physical camera and is in the gated set, but approvals.enabled=false so the approval gate does not block it: it will capture on request with a warning, recording consent as unconfirmed rather than granted. Set approvals.enabled=true to make the approval gate effective, set camera.require_consent=true to block unconfirmed captures, or disable the camera runtime."
	bootAdvisory(msg, func() {
		log.Warn().
			Str("tool", toolName).
			Bool("camera_enabled", true).
			Bool("approvals_enabled", false).
			Msg(msg)
	})
}

// warnUnattendedCameraCapture tells the operator, at boot, when the opt-ins that let a turn with no
// human present trigger a physical camera capture are in force together: camera.enabled,
// approvals.enabled=false, and camera.require_consent=false. With all three set the interactive gate
// is a no-op AND require_consent is off, so the unconfirmed-consent capture the tool submits is not
// blocked by anything.
//
// The turn class this is about is the AUTONOMOUS one (cron/agency), which resolves to
// AuthoritySelfGenerated and therefore CLEARS the RiskDangerous authority floor camera_capture sits
// behind. An ambient listen turn does NOT: PresetListen pins it to AuthorityExternal, and the policy
// engine denies a RiskDangerous tool below AuthoritySelfGenerated whatever these three settings say
// (pinned by TestAuthorityFloor_AmbientTurnCannotInvokeDangerousTool in internal/agent/policy).
// This advisory previously named the ambient case and listed listen.enabled as a trigger, which was
// wrong in both directions: it warned about a capture the floor already refused, and it stayed silent
// for the autonomous capture that can really happen when listen is off.
//
// It ADVISES and does not restrict, matching the advise-not-parent posture: every one is a
// non-default opt-in the operator may want. But a compound exposure that no single setting names is
// exactly what an operator should hear from their own daemon rather than discover in the field.
func warnUnattendedCameraCapture(cfg *core.Config) {
	unattendedCameraExposed := cfg.Camera.Enabled && !cfg.Approvals.Enabled &&
		!cfg.Camera.RequireConsent
	if !unattendedCameraExposed {
		return
	}
	const msg = "camera.enabled while approvals.enabled=false and camera.require_consent=false: an autonomous (cron/agency) turn can trigger a camera_capture with no approval prompt and no per-capture consent, so a photo can be taken with no human present. Enable approvals.enabled, or set camera.require_consent=true, to restore a gate. Ambient listen turns are separately refused by the authority floor and are not affected by this."
	bootAdvisory(msg, func() {
		log.Warn().
			Bool("camera_enabled", true).
			Bool("approvals_enabled", false).
			Bool("camera_require_consent", false).
			Msg(msg)
	})
}
