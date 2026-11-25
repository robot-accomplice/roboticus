package calendar

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeTokens hands out "tok-1" until it is invalidated, then "tok-2".
type fakeTokens struct {
	mu          sync.Mutex
	gen         int
	invalidated int
}

func (f *fakeTokens) Token(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gen == 0 {
		f.gen = 1
	}
	return "tok-" + string(rune('0'+f.gen)), nil
}

func (f *fakeTokens) Invalidate() {
	f.mu.Lock()
	f.gen++
	f.invalidated++
	f.mu.Unlock()
}

// An OAuth2 access token lives about an hour. Before this fix the client signed every request
// with the token it was built with, so every CalDAV call failed with 401 an hour after boot until
// the operator restarted the daemon. With a token source, a 401 must drop the token, fetch a new
// one, and repeat the request once with the same body.
func TestClient_RetriesOnceWithAFreshTokenAfterA401(t *testing.T) {
	var mu sync.Mutex
	var auths, bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		bodies = append(bodies, string(body))
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer tok-2" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(emptyMultistatus))
	}))
	t.Cleanup(srv.Close)

	tokens := &fakeTokens{}
	client := testClient(t, srv, func(c *Config) { c.TokenSource = tokens })
	start, end := testRange()
	if _, err := client.ListEvents(context.Background(), start, end); err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(auths) != 2 || auths[0] != "Bearer tok-1" || auths[1] != "Bearer tok-2" {
		t.Fatalf("Authorization headers = %q, want the stale token then the fresh one", auths)
	}
	if bodies[0] == "" || bodies[0] != bodies[1] {
		t.Fatalf("the retry must resend the same REPORT body; got %q then %q", bodies[0], bodies[1])
	}
	if tokens.invalidated != 1 {
		t.Fatalf("Invalidate called %d times, want 1", tokens.invalidated)
	}
}

// A second 401 is a real authorization failure (revoked grant, wrong scope). The client must
// report it and must not loop: each retry costs a token-endpoint call.
func TestClient_ReportsASecond401WithoutLooping(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)

	client := testClient(t, srv, func(c *Config) { c.TokenSource = &fakeTokens{} })
	start, end := testRange()
	_, err := client.ListEvents(context.Background(), start, end)
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v, want the 401 reported", err)
	}
	if calls != 2 {
		t.Fatalf("server saw %d requests, want 2 (one try, one retry)", calls)
	}
}

// A token source is a credential like the others. Two credentials are ambiguous.
func TestNewClient_RejectsATokenSourceWithAnotherCredential(t *testing.T) {
	for name, adjust := range map[string]func(*Config){
		"basic":  func(c *Config) { c.Username, c.Password = "zack", "secret" },
		"bearer": func(c *Config) { c.BearerToken = "a-token" },
	} {
		cfg := Config{CalendarURL: "https://dav.example.com/cal/", TokenSource: &fakeTokens{}}
		adjust(&cfg)
		if _, err := NewClient(cfg); err == nil {
			t.Errorf("%s: a token source with a second credential was accepted", name)
		}
	}
}
