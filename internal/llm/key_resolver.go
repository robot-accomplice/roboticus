// key_resolver.go owns how API keys are resolved from the keystore.
//
// THE DEFECT (KOP-107 (#341)): this was an exported, assignable package variable
//
//	var KeyResolver func(keystoreKey string) string
//
// reassigned at five sites, only ONE of which restored the previous value, with no lock on either
// the writes or the reads. Four of those sites -- the main service build, the benchmark runtime, the
// mechanic scratchpad distiller, the mechanic workspace judge -- each installed their own copy of the
// identical `ks.GetOrEmpty` closure behind their own copy of the `ks != nil && ks.IsUnlocked()`
// guard. Those subsystems can run concurrently in one process: benchmark and mechanic paths are
// triggered from the CLI and HTTP while the main service is live. So a resolver swap in one was an
// unsynchronised write visible to every in-flight NewClient and embedding call in the others -- a
// data race on the value used to fetch API keys.
//
// One of the four was added in this release cycle, copied from another without noticing it mutated a
// global. That is how the class propagates: the assignment reads as configuration.
//
// Two things changed. The variable is unexported and read through an atomic, so the race is gone and
// no code outside this package can assign it. And the four copies collapse into
// InstallKeystoreResolver, so "how a key is resolved" has one definition instead of four that are
// only identical until one of them is edited.
//
// WHAT REMAINS, stated rather than implied: the resolver is still PROCESS-scoped. That is defensible
// -- there is exactly one keystore per process, and the resolver is a property of that keystore, not
// of any particular client -- but the fully explicit form threads it through llm.ServiceConfig into
// each Client and EmbeddingClient. That is a signature change across NewClient, NewClientWithHTTP
// and NewEmbeddingClient, which 16 files construct, and it is mechanical rather than subtle. It is
// deliberately NOT bundled into a change whose purpose is to remove a data race on a credential
// path; a broad mechanical refactor landing in the same commit would make the race fix impossible to
// review on its own. Tracked in KOP-120 (#354).
package llm

import (
	"sync/atomic"

	"roboticus/internal/core"
	"roboticus/internal/keystore"
)

// KeyResolverFunc resolves an API key from the keystore by key name. Returning "" means "not found";
// callers fall through to the next candidate name.
type KeyResolverFunc func(keystoreKey string) string

// keyResolver is read on every client construction and every embedding auth. An atomic.Pointer makes
// the swap race-free without putting a mutex on a hot read path.
var keyResolver atomic.Pointer[KeyResolverFunc]

// KeystoreResolver returns the resolver for a keystore, or nil for a nil or locked one.
//
// This is what a caller passes to ServiceConfig.KeyResolver so a service authenticates through its
// OWN keystore (KOP-120 (#354)). InstallKeystoreResolver below sets the same function process-wide, and
// remains for the paths that build providers outside a service.
func KeystoreResolver(ks *keystore.Keystore) KeyResolverFunc {
	if ks == nil || !ks.IsUnlocked() {
		return nil
	}
	return func(keystoreKey string) string { return ks.GetOrEmpty(keystoreKey) }
}

// InstallKeystoreResolver points key resolution at the operator's keystore. It is the ONE definition
// of how a key is resolved, called by every subsystem that used to install its own copy.
//
// A nil or locked keystore installs nothing and leaves any existing resolver in place: a subsystem
// starting up with no keystore must not blank the resolver the running service is using. That case
// is exactly what the four scattered `ks != nil && ks.IsUnlocked()` guards were each expressing, and
// having it in one place is why it can no longer be got wrong in one of them.
// It takes the CONCRETE *keystore.Keystore rather than a narrow interface on purpose: several callers
// hold a possibly-nil *keystore.Keystore, and passing one through an interface parameter produces a
// non-nil interface wrapping a nil pointer, so the nil check would pass and IsUnlocked would panic
// on the nil receiver. A narrower parameter type would be tidier and wrong.
func InstallKeystoreResolver(ks *keystore.Keystore) {
	if fn := KeystoreResolver(ks); fn != nil {
		SetKeyResolver(fn)
	}
}

// SetKeyResolver installs a resolver directly. Used by InstallKeystoreResolver and by the one caller
// that genuinely needs a DIFFERENT resolver for a scoped operation (keystore verification).
func SetKeyResolver(fn KeyResolverFunc) {
	if fn == nil {
		keyResolver.Store(nil)
		return
	}
	keyResolver.Store(&fn)
}

// WithKeyResolver installs a resolver and returns a restore function for its previous value.
//
// This is the shape the ONE site that restored had to hand-roll. Making it the API means a scoped
// swap cannot forget to restore in the way the other four did: the restore comes back with the
// installation, so `defer restore()` is the obvious thing to write.
func WithKeyResolver(fn KeyResolverFunc) (restore func()) {
	prev := keyResolver.Load()
	SetKeyResolver(fn)
	return func() { keyResolver.Store(prev) }
}

// resolveKey returns the key for a keystore name, or "" when no resolver is installed.
//
// This is the PROCESS-SCOPED fallback, used only by providers that carry no resolver of their own.
// Provider.resolveKey is the primary path (KOP-120 (#354)): the resolver belongs to the provider being
// authenticated, and threading it there let every consumer inherit it without a single constructor
// signature changing. This remains for the paths that build a Provider outside ProvidersFromConfig.
func resolveKey(keystoreKey string) string {
	fn := keyResolver.Load()
	if fn == nil {
		return ""
	}
	return (*fn)(keystoreKey)
}

// keyResolverFor returns the resolver a provider should use: its own, or the process-scoped
// fallback. One place decides that precedence, so no call site can get it half right.
func keyResolverFor(p *Provider) KeyResolverFunc {
	if p != nil && p.resolveKey != nil {
		return p.resolveKey
	}
	return resolveKey
}

// WithKeyResolverFor returns a copy of p that resolves its key through fn. It is how a caller gives
// ONE provider its own resolver -- two services in one process can now authenticate against
// different keystores, which the package-level variable made impossible to express.
func WithKeyResolverFor(p Provider, fn KeyResolverFunc) Provider {
	p.resolveKey = fn
	return p
}

// HasKeyResolver reports whether key resolution is wired. It exists so a caller can tell "no
// resolver installed" from "resolver installed, key genuinely absent" -- two very different
// operator-facing problems that an empty string alone cannot distinguish.
func HasKeyResolver() bool { return keyResolver.Load() != nil }

// ResolveProviderKey returns a provider's key from the process keystore resolver, trying the same
// lookup names a provider client tries ({provider}_api_key, then provider_key:{provider}). It
// returns "" when no resolver is installed or no name holds a key. It is for consumers that call a
// provider's API without building a Client, such as the speech backends.
func ResolveProviderKey(provider string) string {
	for _, name := range core.ProviderKeyLookupNames(provider, "") {
		if key := resolveKey(name); key != "" {
			return key
		}
	}
	return ""
}
