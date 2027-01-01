package daemon

import (
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

func hasSidecarProvider(providers []llm.Provider) bool {
	for _, p := range providers {
		if strings.EqualFold(p.Name, llm.SidecarChatProviderName) {
			return true
		}
	}
	return false
}

func hasSidecarFallback(fallbacks []string) bool {
	for _, f := range fallbacks {
		if strings.HasPrefix(strings.ToLower(f), strings.ToLower(llm.SidecarChatProviderName)+"/") {
			return true
		}
	}
	return false
}

// chatHostConfig reuses the chat-sidecar test helper so "enabled" means what EffectiveChatHost means
// -- the flag AND a configured GGUF spec -- rather than a flag this test invented.
func chatHostConfig(t *testing.T, enabled bool) *core.Config {
	t.Helper()
	if enabled {
		return cfgWithChatHost(t.TempDir(), true, fullChatSpec())
	}
	return cfgWithChatHost(t.TempDir(), false, nil)
}

// THE OUTAGE, pinned at the seam that actually runs at boot.
//
// 8456c933 fixed a verified 100% production outage: every chat request returned 500 because a
// disabled-and-unreachable bundled chat host was registered as a routing candidate, an unpinned call
// reached it, and the breaker opened on connection-refused while the healthy configured primary was
// never tried for that call.
//
// The test that shipped with that fix drove pruneUnreachableBundledChat -- which belongs to the
// benchmark runtime and is used by nothing else -- while its name and comment claimed to pin the
// boot seam. The boot path had no coverage at all (KOP-99 (#333)). This drives assembleChatProviders, which
// buildLLMService now calls.
func TestAssembleChatProviders_DisabledAndUnreachableIsNotRegistered(t *testing.T) {
	providers, fallbacks := assembleChatProviders(chatHostConfig(t, false), func() bool { return false })

	if hasSidecarProvider(providers) {
		t.Error("a disabled host with nothing serving its port must NOT be a routing candidate: an unpinned call reaches it, the breaker opens on connection-refused, and every request 500s")
	}
	if hasSidecarFallback(fallbacks) {
		t.Error("the sidecar must not be appended to the fallback chain when nothing is listening")
	}
}

// The benefit the original design was reaching for, preserved: a sidecar someone started by hand, or
// one an install just enabled, is usable without rebuilding the boot-time router. The rule is about
// REACHABILITY, not about the flag, so this direction has to hold or the fix was an over-correction.
func TestAssembleChatProviders_DisabledButListeningIsStillRegistered(t *testing.T) {
	providers, fallbacks := assembleChatProviders(chatHostConfig(t, false), func() bool { return true })

	if !hasSidecarProvider(providers) {
		t.Error("something IS serving the port; the route is usable and must be registered")
	}
	if !hasSidecarFallback(fallbacks) {
		t.Error("a reachable sidecar must be appended to the fallback chain as a last resort")
	}
}

// When the host is enabled, ProvidersFromConfig owns the registration and the probe must not be
// consulted at all: a boot-time TCP probe against a host that is starting under us would race, and
// deciding to drop a route the operator explicitly enabled on the strength of that race is worse
// than the outage this whole seam exists to prevent.
func TestAssembleChatProviders_EnabledHostDoesNotConsultTheProbe(t *testing.T) {
	probed := false
	providers, _ := assembleChatProviders(chatHostConfig(t, true), func() bool {
		probed = true
		return false
	})

	if probed {
		t.Error("the reachability probe must not run for an explicitly enabled host; a boot-time race would drop a route the operator asked for")
	}
	if !hasSidecarProvider(providers) {
		t.Error("an enabled chat host must be a routing candidate")
	}
}

// A nil probe is the boot-order case (nothing to probe with yet). It must fall to NOT registering,
// because that is the safe direction: an absent route costs a fallback, a dead route costs the
// request path.
func TestAssembleChatProviders_NilProbeFailsClosed(t *testing.T) {
	providers, fallbacks := assembleChatProviders(chatHostConfig(t, false), nil)

	if hasSidecarProvider(providers) || hasSidecarFallback(fallbacks) {
		t.Error("with no way to probe, the route must not be registered: an absent route costs a fallback, a dead route costs every request")
	}
}
