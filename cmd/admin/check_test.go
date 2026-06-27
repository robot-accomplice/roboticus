package admin

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"roboticus/internal/core"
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
