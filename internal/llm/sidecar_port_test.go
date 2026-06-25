package llm

import "testing"

// TestSidecarPortFromEnv pins the soak-port-isolation override: a co-located soak sets
// the env to bind its bundled sidecars off the default ports so they can't collide with
// a production instance's :11435/:11436. Unset/invalid falls back to the default.
func TestSidecarPortFromEnv(t *testing.T) {
	const env = "RB_TEST_SIDECAR_PORT"
	t.Setenv(env, "")
	if got := SidecarPortFromEnv(env, DefaultSidecarPort); got != DefaultSidecarPort {
		t.Errorf("unset must return default %d, got %d", DefaultSidecarPort, got)
	}
	t.Setenv(env, "21435")
	if got := SidecarPortFromEnv(env, DefaultSidecarPort); got != 21435 {
		t.Errorf("override must return 21435, got %d", got)
	}
	for _, bad := range []string{"notaport", "0", "70000", "-5"} {
		t.Setenv(env, bad)
		if got := SidecarPortFromEnv(env, DefaultSidecarPort); got != DefaultSidecarPort {
			t.Errorf("invalid %q must fall back to default, got %d", bad, got)
		}
	}
}
