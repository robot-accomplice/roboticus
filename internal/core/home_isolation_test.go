package core

import "testing"

// setHome redirects the home directory for this test, platform-agnostically.
//
// This mirrors testutil.SetHome, which package core's own tests cannot use: testutil imports core,
// so importing it here would be a cycle. It is deliberately the ONLY home-redirect idiom in this
// package's tests -- see TestHomeIsolationIsCentralized in cmd, which fails any test that reaches
// for HOME/USERPROFILE by hand.
//
// It needs no env vars: every home-derived path in this package (ConfigDir, ConfigFilePath, ~
// expansion, DefaultConfig's path fields, the log dir) resolves through homeDir, which the override
// short-circuits. Tests here spawn no child processes, so there is nothing to inherit env.
func setHome(t *testing.T, home string) {
	t.Helper()
	previous := SetHomeDirOverride(home)
	t.Cleanup(func() { SetHomeDirOverride(previous) })
}

// Guards the fix for the 2026-07-16 config destruction: `go test ./internal/core/` on Windows
// overwrote the operator's live config because the tests isolated with setHome(t, ...), which
// homeDir ignores on Windows in favour of USERPROFILE. The isolation silently did nothing and the
// config writers targeted the real ~/.roboticus.
//
// This asserts the property that actually matters -- redirecting home redirects where config writes
// LAND -- on whatever OS the suite runs on, so the Windows-only failure can no longer hide behind a
// green macOS/Linux run.
func TestSetHome_RedirectsConfigPathOnThisOS(t *testing.T) {
	realPath := ConfigFilePath()

	home := t.TempDir()
	setHome(t, home)

	got := ConfigFilePath()
	if got == realPath {
		t.Fatalf("home redirect did not move the config path: still %s\n"+
			"config writes in tests would hit the developer's REAL config", got)
	}
	if !hasPrefix(got, home) {
		t.Errorf("ConfigFilePath() = %s, want it under the redirected home %s", got, home)
	}
	if dir := ConfigDir(); !hasPrefix(dir, home) {
		t.Errorf("ConfigDir() = %s, want it under the redirected home %s", dir, home)
	}
	// ~ expansion must follow the same redirect, or a config carrying "~/..." paths escapes it.
	if p := expandTilde("~/data.db"); !hasPrefix(p, home) {
		t.Errorf("expandTilde(~/data.db) = %s, want it under the redirected home %s", p, home)
	}
}

func hasPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && s[:len(prefix)] == prefix
}

// A scoped redirect must hand back the redirect it replaced, never clear it. The 2026-11-24 daemon
// failure: TestMain pointed home at a temp dir for the whole package, the first test that called
// testutil.SetHome cleared the override on cleanup, and every later test resolved the real ~/.roboticus.
func TestSetHome_RestoresTheOuterRedirect(t *testing.T) {
	outer := t.TempDir()
	setHome(t, outer)

	t.Run("inner", func(t *testing.T) {
		setHome(t, t.TempDir())
	})

	if got := ConfigFilePath(); !hasPrefix(got, outer) {
		t.Fatalf("after a nested redirect ended, config path = %s, want it under the outer home %s", got, outer)
	}
}
