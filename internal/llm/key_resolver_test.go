package llm

import (
	"sync"
	"testing"
)

// The race this closes (KOP-107 (#341)). KeyResolver was an exported, unsynchronised package variable
// reassigned at five sites while NewClient and the embedding auth path read it, in a process where
// the benchmark runtime and the mechanic paths run concurrently with the live service.
//
// Run with -race, concurrent swap-and-read must be clean. A plain `var f func(...)` fails here.
func TestKeyResolver_ConcurrentSwapAndReadIsRaceFree(t *testing.T) {
	t.Cleanup(func() { SetKeyResolver(nil) })

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			SetKeyResolver(func(string) string { return "key" })
		}(i)
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = resolveKey("anything_api_key")
			_ = HasKeyResolver()
		}()
	}
	wg.Wait()

	// The primary signal is the -race detector, but a test whose only failure mode needs a flag is
	// one that passes silently in every run without it. This post-condition holds regardless: eight
	// writers ran to completion, so a resolver IS installed, and a lost or torn store shows up here
	// as an empty result or a missing resolver.
	if !HasKeyResolver() {
		t.Error("eight writers completed and no resolver is installed: a store was lost")
	}
	if got := resolveKey("anything_api_key"); got != "key" {
		t.Errorf("resolveKey = %q after concurrent installs, want %q: the resolver state is torn", got, "key")
	}
}

// WithKeyResolver exists so a scoped swap CANNOT forget to restore: the restore comes back with the
// installation. The one site that got this right had to hand-roll it; the four that got it wrong
// simply assigned and moved on.
func TestWithKeyResolver_RestoresThePreviousResolver(t *testing.T) {
	t.Cleanup(func() { SetKeyResolver(nil) })
	SetKeyResolver(func(string) string { return "original" })

	restore := WithKeyResolver(func(string) string { return "scoped" })
	if got := resolveKey("k"); got != "scoped" {
		t.Fatalf("scoped resolver not installed, got %q", got)
	}
	restore()
	if got := resolveKey("k"); got != "original" {
		t.Errorf("the previous resolver was not restored, got %q: a scoped verification would leave the process resolving keys through the wrong keystore", got)
	}
}

// Restoring from a state where NOTHING was installed must return to nothing, not to a stale
// resolver. A nil previous value is the boot case, and getting it wrong would silently keep a
// one-shot CLI resolver alive for the process.
func TestWithKeyResolver_RestoresToNoResolver(t *testing.T) {
	t.Cleanup(func() { SetKeyResolver(nil) })
	SetKeyResolver(nil)

	restore := WithKeyResolver(func(string) string { return "scoped" })
	restore()

	if HasKeyResolver() {
		t.Error("nothing was installed before the scoped swap, so nothing must be installed after it")
	}
	if got := resolveKey("k"); got != "" {
		t.Errorf("resolveKey = %q with no resolver installed, want empty", got)
	}
}

// A nil or locked keystore must install NOTHING and leave any existing resolver alone. Four
// subsystems each carried their own copy of this guard; a subsystem starting up without a keystore
// blanking the resolver the live service depends on is precisely what the copies were preventing,
// one of them at a time.
func TestInstallKeystoreResolver_NilKeystoreDoesNotDisturbTheLiveResolver(t *testing.T) {
	t.Cleanup(func() { SetKeyResolver(nil) })
	SetKeyResolver(func(string) string { return "live" })

	// A typed-nil *keystore.Keystore: the exact value the daemon callers hold before a keystore opens.
	InstallKeystoreResolver(nil)

	if got := resolveKey("k"); got != "live" {
		t.Errorf("a nil keystore disturbed the live resolver (got %q): a subsystem booting without a keystore would blank key resolution for the running service", got)
	}
}

// HasKeyResolver has to distinguish "no resolver wired" from "resolver wired, key absent". They are
// different operator problems -- a boot-wiring bug versus a missing keystore entry -- and an empty
// string alone cannot tell them apart.
func TestHasKeyResolver_DistinguishesUnwiredFromKeyMissing(t *testing.T) {
	t.Cleanup(func() { SetKeyResolver(nil) })

	SetKeyResolver(nil)
	if HasKeyResolver() {
		t.Error("no resolver is installed")
	}
	SetKeyResolver(func(string) string { return "" }) // wired, but this key is genuinely absent
	if !HasKeyResolver() {
		t.Error("a resolver IS installed; it just found nothing for this key")
	}
}
