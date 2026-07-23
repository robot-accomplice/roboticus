// capability_ffmpeg.go -- the FFMPEG-CAPTURE half of the capability domain, split from
// capability_backends.go because ffmpeg is a shared capture prerequisite for BOTH the voice and
// camera capabilities, not something specific to one speech backend.
//
// ffmpeg is an external prerequisite this framework never bundles (part 3 of #268): its absence
// must be an ACTIONABLE finding rather than a dead end. mediadevices.ResolveFFmpeg already
// classifies a missing ffmpeg into an install command, so this check asks that same resolver the
// same question the runtime asks at capture time, and reports its answer -- never re-deriving the
// hint itself.

package mechanic

import (
	"fmt"

	"roboticus/internal/mediadevices"
)

// checkFFmpegCapture reports a missing ffmpeg when a capability that depends on it -- voice or
// camera -- is enabled. Neither being enabled means ffmpeg's absence affects nothing on this
// instance, so the check declines rather than reporting a problem nobody has (standard 3).
func (d capabilityDomain) checkFFmpegCapture(report *DomainReport, a *CapabilityAnalysis) {
	if d.cfg == nil || (!d.cfg.Voice.Enabled && !d.cfg.Camera.Enabled) {
		return
	}
	a.FFmpegChecked = true
	if _, err := mediadevices.ResolveFFmpeg(""); err != nil {
		report.Proposed = append(report.Proposed, Action{
			Summary:     fmt.Sprintf("voice and/or camera capture depend on ffmpeg, and it is not usable on this box: %s", err),
			Remediation: err.Error(),
		})
	}
}
