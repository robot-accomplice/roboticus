// capability_ffmpeg.go -- the FFMPEG-CAPTURE half of the capability domain, split from
// capability_backends.go because ffmpeg is a shared capture prerequisite for BOTH the voice and
// camera capabilities, not something specific to one speech backend.
//
// ffmpeg is an external prerequisite this framework never bundles (part 3 of KOP-36 (#268)): its absence
// must be an ACTIONABLE finding rather than a dead end. mediadevices.ResolveFFmpeg already
// classifies a missing ffmpeg into an install command, so this check asks that same resolver the
// same question the runtime asks at capture time, and reports its answer -- never re-deriving the
// hint itself.

package mechanic

import (
	"fmt"

	"roboticus/internal/camera"
	"roboticus/internal/mediadevices"
	"roboticus/internal/voice"
)

// checkFFmpegCapture reports a missing ffmpeg when a capability that depends on it -- voice or
// camera -- is enabled. Neither being enabled means ffmpeg's absence affects nothing on this
// instance, so the check declines rather than reporting a problem nobody has (standard 3).
func (d capabilityDomain) checkFFmpegCapture(report *DomainReport, a *CapabilityAnalysis) {
	if d.cfg == nil || (!d.cfg.Voice.Enabled && !d.cfg.Camera.Enabled) {
		return
	}
	a.FFmpegChecked = true
	// Each enabled capability is asked with ITS OWN configured path, through the same mapping its
	// live capture path uses, because they are separate settings that can point at different
	// binaries:
	//
	//   voice  -> mediaingress.Prepare -> voice.NewTranscriptionService (voice.ConfigFromCore)
	//             -> NewWhisperCPPTranscriber -> mediadevices.ResolveFFmpeg(cfg.FFmpegPath)
	//   camera -> camera.NewConfiguredService (camera.ConfigFromCore) -> BuildProvider
	//             -> NewFFmpegAVFoundationProvider -> mediadevices.ResolveFFmpeg(cfg.FFmpegPath)
	//
	// Asking with the same value the live path uses is what stops the mechanic reporting
	// broken-when-healthy. KOP-144 (#381): this check previously read the VOICE path for both, so a
	// camera-only box (voice disabled) was checked against an empty string and fell back to
	// PATH-only, reporting ffmpeg missing while the configured camera binary resolved fine.
	for _, capability := range []struct {
		name    string
		enabled bool
		path    string
	}{
		{"voice", d.cfg.Voice.Enabled, voice.ConfigFromCore(*d.cfg).FFmpegPath},
		{"camera", d.cfg.Camera.Enabled, camera.ConfigFromCore(d.cfg.Camera).FFmpegPath},
	} {
		if !capability.enabled {
			continue
		}
		if _, err := mediadevices.ResolveFFmpeg(capability.path); err != nil {
			report.Proposed = append(report.Proposed, Action{
				Summary:     fmt.Sprintf("%s capture depends on ffmpeg, and it is not usable on this box: %s", capability.name, err),
				Remediation: err.Error(),
			})
		}
	}
}
