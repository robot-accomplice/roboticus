package core

import (
	"fmt"
	"runtime"
	"strings"
)

// Coherence validators reject configs whose individually-valid fields cannot work
// together — as opposed to the field-level checks in config_validation.go. The first
// such rule guards the v1.6.0 littlelamb footgun; future cross-field rules belong here.

// BundledRuntimeName is THE declaration of the bundled llama.cpp runtime's friendly process
// name, and the only place the string is written. Everything else in the tree derives from it:
// BundledChatRoutePrefix below, config_repair's currentBundledChatProvider, and
// llm.BundledRuntimeName (which is a plain alias, since llm imports core).
//
// It lives in core because core is the lowest package in that import graph, not because
// configuration owns the name. The previous arrangement wrote the literal in three packages and
// held two of them equal to the first with drift tests, because core cannot import llm. A drift
// test proves the copies agree today; it does nothing about the copy existing, which is what
// lets a rename half-land. One declaration plus aliases cannot drift at all, so the drift tests
// were deleted with the copies. Enforced by TestBundledSidecarContract (requirement 1).
const BundledRuntimeName = "bundled-llama.cpp"

// BundledChatRoutePrefix is the provider prefix identifying a route served by the
// bundled llama.cpp chat sidecar (models.local_chat_host).
const BundledChatRoutePrefix = BundledRuntimeName + "/"

// BundledChatFloorGGUFFile is THE declaration of the packaged-floor chat GGUF's filename, and it
// lives here for exactly the reason BundledRuntimeName does: core cannot import llm, and config
// repair has to heal a stale bundled routing pin onto a route naming the GGUF that ACTUALLY ships.
// llm's catalog floor entry derives its File from this constant (llm imports core), so swapping the
// packaged floor is one edit here and every derived route follows it. The previous arrangement wrote
// the filename a second time in core and claimed a drift test held the two equal; the claimed test
// compared llm against itself, so the copy was unguarded and swapping the floor would have healed
// installs onto a route naming a GGUF that no longer ships.
const BundledChatFloorGGUFFile = "Qwen2.5-1.5B-Instruct-Q4_K_M.gguf"

// BundledChatCanonicalPrimary is the canonical bundled chat route: the bundled provider naming the
// packaged floor's REAL filename, never an opaque placeholder. config_repair heals a retired
// placeholder pin onto it, and llm.SidecarChatRoutingSpec() must equal it - pinned from the llm side
// by TestBundledChatCanonicalRouteID, which is a real assertion because the two sides now reach this
// same declaration by different routes (this constant directly, the catalog entry through the spec).
const BundledChatCanonicalPrimary = BundledChatRoutePrefix + BundledChatFloorGGUFFile

// LegacyBundledChatRoutePrefix is the pre-migration prefix still accepted on read
// (config_repair migrates it to BundledChatRoutePrefix).
const LegacyBundledChatRoutePrefix = "bundled-chat/"

// isBundledChatRoute reports whether a route spec is served by the bundled chat host.
func isBundledChatRoute(spec string) bool {
	s := strings.TrimSpace(spec)
	return strings.HasPrefix(s, BundledChatRoutePrefix) || strings.HasPrefix(s, LegacyBundledChatRoutePrefix)
}

// validateVoiceCoherence rejects a whisper sidecar that is enabled but cannot work -
// the whisper-sidecar analogue of validateModelsCoherence's bundled-chat rule: same
// failure class (an enabled runtime dependency that cannot serve), same fix (fail at
// config-validate time instead of a silent runtime dead end). A disabled sidecar is the
// ordinary "no whisper sidecar" state and is never an error, whatever else is unset.
//
// Three ways an enabled sidecar cannot work, in the order an operator hits them: voice
// itself is off, no whisper-server can exist on this platform, or the pinned artifact is
// incomplete. All three matter more here than for any other backend because an enabled
// sidecar is THE transcriber with no fallback (voice.configureTranscriber), so each of
// them means no speech-to-text at all rather than a degraded one.
//
// The pinning requirement itself is not restated here: WhisperSpec.missingConfigFields
// owns it, this reads "configured" as an empty missing-list and hands the same list back
// to the operator as the remediation.
func (c *Config) validateVoiceCoherence() error {
	if !c.Voice.WhisperSidecarEnable {
		return nil
	}
	// The sidecar is a VOICE backend, and every other voice surface is gated on
	// [voice].enabled: readiness returns nothing, LocalBackendProblems returns nothing,
	// and the mechanic reports nothing while it is false. A daemon that provisioned a
	// model, spawned whisper-server and bound two loopback ports underneath all of that
	// silence would be running work no surface admits exists. One gate, stated once:
	// whisper_sidecar_enable requires voice.enabled. It is enforced here so the operator
	// is told at config time, and again in the daemon (startWhisperSidecar) because a
	// hand-edited or partially-migrated config reaches the daemon without passing here.
	if !c.Voice.Enabled {
		return fmt.Errorf("%w: [voice].whisper_sidecar_enable is true but [voice].enabled is false; the sidecar is a voice backend and every readiness, mechanic and status surface reports nothing while voice is off; set voice.enabled = true (or set voice.whisper_sidecar_enable = false)", ErrConfig)
	}
	// Refuse to advertise a capability that cannot exist on this box: no release carries
	// a whisper-server for this platform, and none is installed, so enabling the sidecar
	// would select it as THE transcriber (voice.configureTranscriber has no fallback by
	// design) and turn speech-to-text off entirely.
	if !whisperSidecarPackaged() && !c.whisperSidecarBinaryPresent() {
		return fmt.Errorf("%w: [voice].whisper_sidecar_enable is true but no whisper-server is packaged for %s/%s and none is installed at %s; the enabled sidecar is the only speech-to-text path, so this would disable transcription entirely; install a whisper-server there (or set voice.whisper_sidecar_enable = false)",
			ErrConfig, runtime.GOOS, runtime.GOARCH, WhisperSidecarBinaryPath(InstanceDir(c)))
	}
	missing := c.Voice.WhisperSidecarSpec().missingConfigFields()
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("%w: [voice].whisper_sidecar_enable is true but the pinned whisper spec is not configured; set %s (or set voice.whisper_sidecar_enable = false)", ErrConfig, strings.Join(missing, ", "))
}

// validateModelsCoherence rejects a routing config that names the bundled chat host on
// a primary or fallback route while that host is not enabled — the exact v1.6.0
// littlelamb footgun (primary=bundled route, local_chat_host.enable=false), which
// previously degraded silently to a fallback/floor and cost a 600s soak timeout. Fail
// fast + loud instead. GGUF configuration is intentionally NOT checked here: an empty
// GGUF is valid at config time (the release package-default supplies one), so requiring
// it would brick a legitimate enable=true config; whether a resolvable model exists is a
// runtime concern. Keyless CLOUD fallbacks are out of scope (roadmap #298). Synthetic
// bundled/ollama providers are intentionally not checked against c.Providers (they are
// not keys there).
func (c *Config) validateModelsCoherence() error {
	routes := append([]string{c.Models.Primary}, c.Models.Fallback...)
	for _, spec := range routes {
		if isBundledChatRoute(spec) && !c.Models.LocalChatHost.Enable {
			return fmt.Errorf("%w: route %q names the bundled chat host but [models.local_chat_host].enable is false; set it true (or choose a different route)", ErrConfig, spec)
		}
	}
	return nil
}
