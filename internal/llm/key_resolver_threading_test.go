package llm

import (
	"testing"

	"roboticus/internal/core"
)

// THE CAPABILITY THE PACKAGE-LEVEL VARIABLE MADE IMPOSSIBLE (KOP-120 (#354)): two services in one process,
// each authenticating through its own keystore.
//
// This is the verification the issue asked for, and it is the honest test of whether the resolver is
// really threaded or merely tidied. With a single process-scoped variable, whichever service was
// constructed last decided every key in the process -- there was no way to express the question, let
// alone assert an answer.
func TestKeyResolver_TwoServicesResolveThroughTheirOwnKeystores(t *testing.T) {
	t.Cleanup(func() { SetKeyResolver(nil) })
	SetKeyResolver(func(string) string { return "process-wide" })

	provider := Provider{Name: "acme", URL: "http://example.invalid", Format: FormatOpenAI}

	first := WithKeyResolverFor(provider, func(string) string { return "keystore-A" })
	second := WithKeyResolverFor(provider, func(string) string { return "keystore-B" })

	clientA, err := NewClient(&first)
	if err != nil {
		t.Fatalf("client A: %v", err)
	}
	clientB, err := NewClient(&second)
	if err != nil {
		t.Fatalf("client B: %v", err)
	}

	if clientA.apiKey != "keystore-A" {
		t.Errorf("client A resolved %q, want keystore-A", clientA.apiKey)
	}
	if clientB.apiKey != "keystore-B" {
		t.Errorf("client B resolved %q, want keystore-B: both clients share one resolver, so the "+
			"threading is cosmetic", clientB.apiKey)
	}
	if clientA.apiKey == clientB.apiKey {
		t.Error("both clients resolved the same key: a per-provider resolver is not being honoured")
	}
}

// A provider with no resolver of its own falls back to the process-scoped one, so every existing
// caller keeps working unchanged. Without this the threading would be a breaking change dressed as
// a refactor.
func TestKeyResolver_ProviderWithoutOneUsesTheProcessFallback(t *testing.T) {
	t.Cleanup(func() { SetKeyResolver(nil) })
	SetKeyResolver(func(string) string { return "process-wide" })

	p := Provider{Name: "acme", URL: "http://example.invalid", Format: FormatOpenAI}
	client, err := NewClient(&p)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	if client.apiKey != "process-wide" {
		t.Errorf("apiKey = %q, want the process fallback: existing callers that install a global would break", client.apiKey)
	}
}

// A service-wide resolver reaches its providers, but must NOT overwrite one a caller set
// deliberately on a specific provider. A default that clobbers an explicit choice is worse than no
// default: the caller's instruction is silently discarded.
func TestKeyResolver_ServiceDefaultDoesNotOverrideAPerProviderChoice(t *testing.T) {
	t.Cleanup(func() { SetKeyResolver(nil) })

	plain := Provider{Name: "plain", URL: "http://example.invalid", Format: FormatOpenAI, IsLocal: false}
	explicit := WithKeyResolverFor(
		Provider{Name: "explicit", URL: "http://example.invalid", Format: FormatOpenAI},
		func(string) string { return "explicit-key" },
	)

	svc, err := NewService(ServiceConfig{
		Providers:   []Provider{plain, explicit},
		Primary:     "plain/model",
		KeyResolver: func(string) string { return "service-key" },
	}, nil)
	if err != nil {
		t.Fatalf("service: %v", err)
	}

	if got := svc.providers["plain"].apiKey; got != "service-key" {
		t.Errorf("the service resolver did not reach a plain provider: got %q", got)
	}
	if got := svc.providers["explicit"].apiKey; got != "explicit-key" {
		t.Errorf("the service default overwrote a deliberate per-provider resolver: got %q, want explicit-key", got)
	}
}

// A local provider needs no key at all, and must not consult any resolver: asking for a credential
// that does not exist invites a keystore prompt on a path that never authenticates.
func TestKeyResolver_LocalProviderResolvesNothing(t *testing.T) {
	called := false
	p := WithKeyResolverFor(
		Provider{Name: "local", URL: "http://127.0.0.1:11434", Format: FormatOpenAI, IsLocal: true},
		func(string) string { called = true; return "should-not-be-asked" },
	)
	client, err := NewClient(&p)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	if called {
		t.Error("a LOCAL provider consulted the key resolver; it never authenticates")
	}
	if client.apiKey != "" {
		t.Errorf("a local provider carries an API key (%q)", client.apiKey)
	}
	_ = core.ProviderKeyLookupNames
}
