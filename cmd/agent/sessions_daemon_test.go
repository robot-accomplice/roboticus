package agent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestFetchSessionsFromDaemon pins the #13 daemon-routed read: a 200 parses the daemon's
// session list, and a non-200 returns an error rather than a silently-empty result.
func TestFetchSessionsFromDaemon(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"sessions":[{"id":"a"},{"id":"b"}]}`))
	}))
	defer ok.Close()
	data, err := fetchSessionsFromDaemon(context.Background(), ok.URL, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if sessions, _ := data["sessions"].([]any); len(sessions) != 2 {
		t.Fatalf("expected 2 sessions, got %v", data["sessions"])
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }))
	defer bad.Close()
	if _, err := fetchSessionsFromDaemon(context.Background(), bad.URL, 100, ""); err == nil {
		t.Error("a non-200 from the daemon must error, not silently return empty (#13 fail-loud)")
	}
}

// KOP-202: with server.api_key set, the CLI must present the key, and a 401/403 must surface
// as a refusal (resolveSessions then errors) instead of a silent read of the local database.
func TestFetchSessionsFromDaemon_SendsKeyAndReportsRefusal(t *testing.T) {
	keyed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "k" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"sessions":[]}`))
	}))
	defer keyed.Close()

	if _, err := fetchSessionsFromDaemon(context.Background(), keyed.URL, 10, "k"); err != nil {
		t.Fatalf("with key: %v", err)
	}
	_, err := fetchSessionsFromDaemon(context.Background(), keyed.URL, 10, "")
	if !errors.Is(err, errDaemonRefused) {
		t.Fatalf("without key: err=%v, want errDaemonRefused", err)
	}
}
