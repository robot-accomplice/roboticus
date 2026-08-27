//go:build darwin && cgo

// The cgo constraint is load-bearing: the disclaim spawn this file tests lives behind import
// "C", which CGO_ENABLED=0 cross-compiles (the CI Build job) exclude, so without it this test
// references symbols nothing defines on darwin/amd64-from-linux.
package voice

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// responsibility_spawnattrs_setdisclaim is a PRIVATE libSystem symbol. Weak-linking it means its
// absence on some macOS leaves the resolved address nil instead of failing dyld and taking the whole
// daemon down at load. When the symbol cannot be resolved, the mac Speech spawn path must degrade to a
// classified FailureUnavailable naming the missing capability, never panic or crash. The mutation that
// reddens this: making the symbol a hard load-time dependency again (dropping the runtime guard).
func TestRunMacOSSpeechHelper_ClassifiesMissingDisclaimSymbol(t *testing.T) {
	prev := disclaimSpawnAvailable
	disclaimSpawnAvailable = func() bool { return false }
	t.Cleanup(func() { disclaimSpawnAvailable = prev })

	_, _, _, err := runMacOSSpeechHelper(context.Background(), "/bin/true", nil, t.TempDir())
	if err == nil {
		t.Fatal("a missing disclaim symbol must surface as a classified error, got nil")
	}
	var ve *Error
	if !errors.As(err, &ve) {
		t.Fatalf("error must be a classified voice.Error, got %T: %v", err, err)
	}
	if ve.Class != FailureUnavailable {
		t.Errorf("class = %q, want %q so the daemon degrades the feature instead of crashing", ve.Class, FailureUnavailable)
	}
	if !strings.Contains(err.Error(), "disclaim") {
		t.Errorf("error must name the missing capability so an operator can diagnose it; got: %v", err)
	}
}

// The healthy path. responsibility_spawnattrs_setdisclaim has shipped in libSystem since long
// before Go's minimum supported macOS, so on any host that can run this darwin test the symbol is
// genuinely present and the probe MUST report true. Asserting that (rather than skipping when it is
// false) is what makes this test fail (not silently skip) if kopos_disclaim_available or
// disclaimSpawnAvailable is degraded to a constant false, which would otherwise ship the feature
// permanently unavailable on every supported machine with green CI. It then proves the guard lets a
// real spawn proceed past the check instead of short-circuiting to FailureUnavailable.
func TestDisclaimSpawnAvailable_TrueOnSupportedMacOS(t *testing.T) {
	if !disclaimSpawnAvailable() {
		t.Fatal("responsibility_spawnattrs_setdisclaim must resolve on any supported macOS; a false probe here degrades the mac Speech feature to permanently unavailable")
	}
	// The symbol resolves, so the guard must let the spawn proceed rather than short-circuit to
	// FailureUnavailable. /usr/bin/true exits 0, so a successful spawn through the disclaim path
	// returns a nil error and exit code 0.
	_, _, code, err := runMacOSSpeechHelper(context.Background(), "/usr/bin/true", nil, t.TempDir())
	if err != nil {
		t.Fatalf("with the disclaim symbol present the spawn must proceed past the guard; got error: %v", err)
	}
	if code != 0 {
		t.Errorf("exit code = %d, want 0 for /usr/bin/true", code)
	}
}
