package daemon

import (
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/listen"
	"roboticus/internal/pipeline"
)

// A parked approval that originated on the always-on listen surface must RESUME under the ambient
// preset, so the AuthorityAmbient pin (Ceiling=External, can never rise) survives the resume. Resuming
// under PresetChannel loses that pin: the channel-nil branch resolves to External today only by
// accident, but its CEILING rises External->Operator, leaving the safety on an unguarded invariant.
// This test pins the ceiling of the resumed listen turn to External; the mutation that reddens it is
// resuming a listen-origin approval under PresetChannel.
func TestResumePreset_ListenOriginKeepsAmbientCeiling(t *testing.T) {
	cfg := resumePresetFor(listen.ListenPlatform)

	claim := pipeline.ResolveSecurityClaim(cfg.AuthorityMode, nil, core.ClaimSecurityConfig{})
	if claim.Ceiling != core.AuthorityExternal {
		t.Fatalf("a resumed listen-origin turn must keep Ceiling=External so an ambient wake phrase can never escalate; got Ceiling=%v (AuthorityMode=%v)", claim.Ceiling, cfg.AuthorityMode)
	}
}

// A non-listen platform must still resume under the ordinary channel preset: the ambient pin is
// specific to the unauthenticated microphone and must not be applied to authenticated channels.
func TestResumePreset_ChannelOriginUsesChannelPreset(t *testing.T) {
	cfg := resumePresetFor("slack")
	if cfg.AuthorityMode != pipeline.AuthorityChannel {
		t.Errorf("a non-listen platform must resume under AuthorityChannel, got %v", cfg.AuthorityMode)
	}
}
