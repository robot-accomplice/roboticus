package updatecmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/cmd/internal/testhelp"
	"roboticus/internal/testutil"
)

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"2026.04.05", "2026.04.05", 0},
		{"2026.04.06", "2026.04.05", 1},
		{"2026.04.04", "2026.04.05", -1},
		{"v1.2.0", "1.10.0", -1},
	}

	for _, tt := range tests {
		if got := compareVersions(tt.a, tt.b); got != tt.want {
			t.Fatalf("compareVersions(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

// A prerelease build (e.g. a locally built "1.1.2-dev.<sha>") must sort STRICTLY
// BELOW the same-base release "1.1.2", per semver: "1.1.2-dev" precedes "1.1.2".
// The naive dotted compare did the opposite — it Atoi-failed on "2-dev" and fell
// back to a string compare where "2-dev" > "2" — so a dev build was treated as
// newer than the release. That made `upgrade all` decide it was already up to
// date and never install the real release, leaving "-dev" parked on the
// instance. This test encodes WHY the order matters: it is the gate that lets a
// dev build upgrade to its release.
func TestCompareVersionsPrereleaseOrdersBelowSameBaseRelease(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"1.1.2-dev.06be37e8", "1.1.2", -1}, // dev build is OLDER than its release
		{"1.1.2", "1.1.2-dev.06be37e8", 1},  // release is NEWER than the dev build
		{"1.1.2-dev.06be37e8", "1.1.2-dev.06be37e8", 0},
		{"1.1.2-dev.aaaaaaa", "1.1.1", 1},     // 1.1.2-dev still beats an older release
		{"1.1.3", "1.1.2-dev.06be37e8", 1},    // a newer release beats an older prerelease
		{"1.1.2-rc.1", "1.1.2", -1},           // any prerelease precedes its release
		{"v1.1.2-dev.06be37e8", "v1.1.2", -1}, // leading v is normalized away
	}
	for _, tt := range tests {
		if got := compareVersions(tt.a, tt.b); got != tt.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

// TestCompareVersions_SourceBuildIsOlderThanRelease pins the fix for a source
// build never upgrading to a release. A `go build` stamps a "dev-<sha>" version
// (a "dev-" prefix, NO numeric semver base), unlike the "1.5.0-dev.<sha>" form the
// prerelease ordering handled. Before the fix, comparing base "dev" against "1.5.0"
// fell through to a lexical compare where "dev" > "1" (ASCII), ranking the dev build
// ABOVE the release and reporting "already up to date" (observed 2026-07-09:
// dev-8605c0b3 would not upgrade to v1.5.0). A dev build must sort OLDER than any
// real release.
func TestCompareVersions_SourceBuildIsOlderThanRelease(t *testing.T) {
	cmp := []struct {
		a, b string
		want int
	}{
		{"dev-8605c0b3", "1.5.0", -1}, // the exact repro: source build is older than the release
		{"1.5.0", "dev-8605c0b3", 1},
		{"dev-8605c0b3", "dev-8605c0b3", 0},
		{"dev", "1.0.0", -1},
	}
	for _, tt := range cmp {
		if got := compareVersions(tt.a, tt.b); got != tt.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}

	dev := []struct {
		v    string
		want bool
	}{
		{"dev-8605c0b3", true},
		{"dev", true},
		{"1.5.0", false},
		{"v1.5.0", false},
		{"1.5.0-dev.06be37e8", false}, // numeric base -> a real prerelease, not a source build
	}
	for _, tt := range dev {
		if got := isDevBuild(tt.v); got != tt.want {
			t.Errorf("isDevBuild(%q) = %v, want %v", tt.v, got, tt.want)
		}
	}
}

func TestCheckForUpdate(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v2026.04.10","html_url":"https://example.com/release"}`))
	}))
	defer server.Close()

	origURL := updateCheckURL
	origClient := UpdateHTTPClient
	updateCheckURL = server.URL
	UpdateHTTPClient = server.Client()
	defer func() {
		updateCheckURL = origURL
		UpdateHTTPClient = origClient
	}()

	rel, upToDate, err := checkForUpdate(context.Background(), "2026.04.05")
	if err != nil {
		t.Fatalf("checkForUpdate returned error: %v", err)
	}
	if rel.TagName != "v2026.04.10" {
		t.Fatalf("tag_name = %q", rel.TagName)
	}
	if upToDate {
		t.Fatal("expected update to be available")
	}
}

// TestResolveTargetRelease_PinnedVersionAlwaysInstalls verifies that an
// explicit --version is a deliberate "install this": even when the pinned
// version is OLDER than the running build, resolveTargetRelease reports
// not-up-to-date so the binary is installed (downgrade/reinstall), matching
// install.sh --version. It also confirms the by-tag endpoint is used.
func TestResolveTargetRelease_PinnedVersionAlwaysInstalls(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v1.1.0","html_url":"https://example.com/release/v1.1.0"}`))
	}))
	defer server.Close()

	origFmt := updateReleaseTagURLFormat
	updateReleaseTagURLFormat = server.URL + "/releases/tags/%s"
	defer func() { updateReleaseTagURLFormat = origFmt }()

	rel, upToDate, err := resolveTargetRelease(context.Background(), "1.1.2", "1.1.0")
	if err != nil {
		t.Fatalf("resolveTargetRelease: %v", err)
	}
	if rel.TagName != "v1.1.0" {
		t.Fatalf("tag = %q, want v1.1.0", rel.TagName)
	}
	if upToDate {
		t.Fatal("a pinned --version must report not-up-to-date so it installs (reinstall/downgrade)")
	}
	if !strings.HasSuffix(gotPath, "/releases/tags/v1.1.0") {
		t.Fatalf("by-tag endpoint not used / leading v not added: requested %q", gotPath)
	}
}

// TestResolveTargetRelease_NoPinUsesLatest verifies the default path is
// unchanged: with no pinned version it resolves the latest release and the
// normal up-to-date comparison applies.
func TestResolveTargetRelease_NoPinUsesLatest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v1.1.2","html_url":"https://example.com/latest"}`))
	}))
	defer server.Close()

	origURL := updateCheckURL
	origClient := UpdateHTTPClient
	updateCheckURL = server.URL
	UpdateHTTPClient = server.Client()
	defer func() {
		updateCheckURL = origURL
		UpdateHTTPClient = origClient
	}()

	rel, upToDate, err := resolveTargetRelease(context.Background(), "1.1.2", "")
	if err != nil {
		t.Fatalf("resolveTargetRelease: %v", err)
	}
	if rel.TagName != "v1.1.2" {
		t.Fatalf("tag = %q, want v1.1.2", rel.TagName)
	}
	if !upToDate {
		t.Fatal("no pin with current == latest should report up to date")
	}
}

// TestCheckForUpdate_SourceBuildUpgradesToRelease pins the operator's exact symptom
// end-to-end through checkForUpdate: a source build stamped "dev-8605c0b3" (a "dev-"
// prefix, no numeric semver base) against the published "v1.5.0" must report
// not-up-to-date. Before the fix, checkForUpdate's `!= "dev"` guard only caught the
// literal "dev", and compareVersions ranked base "dev" ABOVE "1.5.0" (lexical), so
// `upgrade all` reported "Already up to date" and the source build never moved to
// the release. Covers any non-numeric base (e.g. the CI "ci-<sha>" stamp) too.
func TestCheckForUpdate_SourceBuildUpgradesToRelease(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v1.5.0","html_url":"https://example.com/release"}`))
	}))
	defer server.Close()

	origURL := updateCheckURL
	origClient := UpdateHTTPClient
	updateCheckURL = server.URL
	UpdateHTTPClient = server.Client()
	defer func() {
		updateCheckURL = origURL
		UpdateHTTPClient = origClient
	}()

	for _, v := range []string{"dev-8605c0b3", "ci-8605c0b3"} {
		_, upToDate, err := checkForUpdate(context.Background(), v)
		if err != nil {
			t.Fatalf("checkForUpdate(%q): %v", v, err)
		}
		if upToDate {
			t.Fatalf("source build %q must not report up to date against v1.5.0", v)
		}
	}
}

func TestCheckForUpdate_DevBuildNeverClaimsUpToDate(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v2026.04.10","html_url":"https://example.com/release"}`))
	}))
	defer server.Close()

	origURL := updateCheckURL
	origClient := UpdateHTTPClient
	updateCheckURL = server.URL
	UpdateHTTPClient = server.Client()
	defer func() {
		updateCheckURL = origURL
		UpdateHTTPClient = origClient
	}()

	_, upToDate, err := checkForUpdate(context.Background(), "dev")
	if err != nil {
		t.Fatalf("checkForUpdate returned error: %v", err)
	}
	if upToDate {
		t.Fatal("dev build should not report up to date")
	}
}

// TestCheckForUpdate_StampedDevBuildUpgradesToSameBaseRelease covers the form
// the bare-"dev" case missed: a locally built binary stamped "1.1.2-dev.<sha>"
// against the published "1.1.2" release. It is not the literal "dev", so the
// "dev" short-circuit does not apply; the comparator must order it BELOW the
// release so `upgrade all` installs the real release instead of leaving the
// dev build (and its "-dev" version) parked on the instance — the exact defect
// the operator hit (`roboticus upgrade all` reporting 1.1.2-dev.06be37e8).
func TestCheckForUpdate_StampedDevBuildUpgradesToSameBaseRelease(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v1.1.2","html_url":"https://example.com/release"}`))
	}))
	defer server.Close()

	origURL := updateCheckURL
	origClient := UpdateHTTPClient
	updateCheckURL = server.URL
	UpdateHTTPClient = server.Client()
	defer func() {
		updateCheckURL = origURL
		UpdateHTTPClient = origClient
	}()

	_, upToDate, err := checkForUpdate(context.Background(), "1.1.2-dev.06be37e8")
	if err != nil {
		t.Fatalf("checkForUpdate returned error: %v", err)
	}
	if upToDate {
		t.Fatal("a stamped dev build of the same base must NOT report up to date against its release")
	}
}

func TestCheckForUpdate_404ClassifiedAsReleaseLookupFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	origURL := updateCheckURL
	origClient := UpdateHTTPClient
	updateCheckURL = server.URL
	UpdateHTTPClient = server.Client()
	defer func() {
		updateCheckURL = origURL
		UpdateHTTPClient = origClient
	}()

	_, _, err := checkForUpdate(context.Background(), "1.0.3")
	if err == nil {
		t.Fatal("expected release lookup error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "release lookup failed") || !strings.Contains(msg, "404 Not Found") || !strings.Contains(msg, server.URL) {
		t.Fatalf("unexpected 404 error: %v", err)
	}
}

func TestRunUpdateMaintenance_DoesNotUseDaemonAPILoopback(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	cleanup := testhelp.SetupForbiddenLoopbackTrap(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("update maintenance hit daemon API loopback: %s %s", r.Method, r.URL.Path)
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer cleanup()

	cfgDir := filepath.Join(home, ".roboticus")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(cfgDir, "roboticus.toml")
	if err := os.WriteFile(cfgPath, []byte("[server]\nport = 18789\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runUpdateMaintenance(cfgPath); err != nil {
		t.Fatalf("runUpdateMaintenance: %v", err)
	}
}
