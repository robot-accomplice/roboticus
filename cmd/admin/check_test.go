package admin

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// TestCheckPrimaryProviderReachable pins the #1-second-instance fix: the mechanic
// `check` must give an HONEST primary-provider verdict, not the old config-presence
// false-green. Specifically, a reachable-but-unusable provider (401 bad credentials,
// 402 no credit) must FAIL — the old code counted any HTTP response as "OK" and printed
// "All checks passed" regardless.
func TestCheckPrimaryProviderReachable(t *testing.T) {
	cfgFor := func(url string) core.Config {
		c := core.Config{Providers: map[string]core.ProviderConfig{"cloud": {URL: url}}}
		c.Models.Primary = "cloud/model"
		return c
	}
	serve := func(code int) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }))
	}

	if ok, _ := checkPrimaryProviderReachable(core.Config{}); ok {
		t.Error("empty primary must not pass")
	}

	ghost := core.Config{}
	ghost.Models.Primary = "ghost/model"
	if ok, msg := checkPrimaryProviderReachable(ghost); ok {
		t.Errorf("primary routing to an unconfigured provider must fail; got ok, msg=%q", msg)
	}

	s200 := serve(http.StatusOK)
	defer s200.Close()
	if ok, msg := checkPrimaryProviderReachable(cfgFor(s200.URL)); !ok {
		t.Errorf("reachable 200 provider must pass; msg=%q", msg)
	}

	s401 := serve(http.StatusUnauthorized)
	defer s401.Close()
	if ok, msg := checkPrimaryProviderReachable(cfgFor(s401.URL)); ok {
		t.Errorf("401 (bad credentials) must FAIL, not false-green; msg=%q", msg)
	}

	s402 := serve(http.StatusPaymentRequired)
	defer s402.Close()
	if ok, msg := checkPrimaryProviderReachable(cfgFor(s402.URL)); ok {
		t.Errorf("402 (out of credit) must FAIL, not false-green; msg=%q", msg)
	}

	// Unreachable (server closed) -> fail.
	sDown := serve(http.StatusOK)
	downURL := sDown.URL
	sDown.Close()
	down := cfgFor(downURL)
	if ok, _ := checkPrimaryProviderReachable(down); ok {
		t.Error("an unreachable primary provider must fail")
	}
}

// A maintenance pass that could not RUN must never be silent.
//
// Encodes WHY, and it is the same defect this file already pinned for the primary
// provider: `check` opened a second store for the domain pass and, when that open
// failed, took no branch at all -- no output, allOK untouched -- so all thirteen
// reportable domains were skipped and the command still printed "All checks
// passed." A green check that verified nothing is worse than a red one, because it
// is trusted. Skipping must be reported AND must fail the run.
func TestCheckMaintenance_StoreOpenFailureIsReportedNotSwallowed(t *testing.T) {
	original := openStoreForCheck
	t.Cleanup(func() { openStoreForCheck = original })
	openStoreForCheck = func() (*db.Store, func(), error) {
		return nil, func() {}, errors.New("database is locked")
	}

	var ok bool
	out := captureAdminStdout(t, func() {
		cfg := core.Config{}
		ok = runMaintenanceCheck(&cfg, nil)
	})

	if ok {
		t.Error("a maintenance pass that never ran must not report success; " +
			"check would go on to print \"All checks passed\" over thirteen unrun domains")
	}
	if !strings.Contains(out, "Maintenance") {
		t.Errorf("the skipped maintenance pass was not mentioned at all; output = %q", out)
	}
	if !strings.Contains(out, "database is locked") {
		t.Errorf("the underlying cause must be surfaced so it can be acted on; output = %q", out)
	}
}

// A config that did not load must also be reported here rather than leaving a
// hole. The config failure already fails the run, but silence about the domains
// hides WHICH checks were not performed.
func TestCheckMaintenance_ConfigFailureIsReported(t *testing.T) {
	var ok bool
	out := captureAdminStdout(t, func() {
		cfg := core.Config{}
		ok = runMaintenanceCheck(&cfg, errors.New("bad config"))
	})
	if ok {
		t.Error("maintenance cannot pass when the config it resolves targets from did not load")
	}
	if !strings.Contains(out, "Maintenance") {
		t.Errorf("no word about the skipped domains; output = %q", out)
	}
}
