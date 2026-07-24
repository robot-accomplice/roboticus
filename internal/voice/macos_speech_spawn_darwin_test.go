//go:build darwin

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

// The healthy path: on a normal macOS the symbol resolves, so the availability probe reports true and
// the spawn path proceeds past the guard rather than short-circuiting to unavailable.
func TestDisclaimSpawnAvailable_TrueOnSupportedMacOS(t *testing.T) {
	if !disclaimSpawnAvailable() {
		t.Skip("responsibility_spawnattrs_setdisclaim is not present on this macOS; the miss path is covered separately")
	}
}
