package api

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// These tests pin the network-edge safeguards the 2026-04 Go port dropped from the Rust
// limiter: client-IP headers are honoured only from a configured trusted proxy, only the
// configured API key earns a per-actor bucket, and the bucket tables are bounded. Each one
// fails against the pre-fix limiter, which trusted X-Real-IP/X-Forwarded-For from any peer,
// minted an actor bucket for any x-api-key value, and grew its maps without limit.

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
}

func mustTrusted(t *testing.T, cidrs ...string) *TrustedProxyCIDRs {
	t.Helper()
	tp := NewTrustedProxyCIDRs()
	if err := tp.SetTrustedProxyCIDRs(cidrs); err != nil {
		t.Fatal(err)
	}
	return tp
}

// A direct client that rotates X-Forwarded-For / X-Real-IP must not get a fresh bucket per
// request: with no trusted proxy, those headers are attacker-controlled, so the limit must key
// on the TCP peer. Before the fix, every spoofed value was a new bucket and the limit never fired.
func TestRateLimit_SpoofedForwardingHeadersFromUntrustedPeerAreIgnored(t *testing.T) {
	h := RateLimitMiddleware(context.Background(), true, 2, 60, NewTrustedProxyCIDRs(), "")(okHandler())
	var codes []int
	for i := 0; i < 4; i++ {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = "203.0.113.9:4000"
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d", i))
		req.Header.Set("X-Real-IP", fmt.Sprintf("192.0.2.%d", i))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		codes = append(codes, rec.Code)
	}
	if codes[2] != http.StatusTooManyRequests || codes[3] != http.StatusTooManyRequests {
		t.Fatalf("spoofed headers from an untrusted peer bypassed the per-IP limit: codes=%v", codes)
	}
}

// Behind a trusted reverse proxy, every client arrives from the proxy's address. The limiter
// must then key on the forwarded client, or one noisy client throttles everyone behind the
// proxy. It must also ignore hops a client prepends itself: only the right-most untrusted hop
// was written by the trusted proxy.
func TestRateLimit_TrustedProxyKeysOnForwardedClient(t *testing.T) {
	h := RateLimitMiddleware(context.Background(), true, 1, 60, mustTrusted(t, "10.0.0.0/8"), "")(okHandler())
	send := func(xff string) int {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = "10.0.0.1:4000"
		req.Header.Set("X-Forwarded-For", xff)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := send("198.51.100.1"); c != http.StatusOK {
		t.Fatalf("first client first request: %d", c)
	}
	if c := send("198.51.100.2"); c != http.StatusOK {
		t.Fatalf("a second client behind the same proxy shared the first client's bucket: %d", c)
	}
	// Same real client, with a forged left-most hop: must still hit 198.51.100.1's bucket.
	if c := send("6.6.6.6, 198.51.100.1"); c != http.StatusTooManyRequests {
		t.Fatalf("a client-prepended XFF hop escaped the limit: %d", c)
	}
}

func TestClientIP(t *testing.T) {
	trusted := mustTrusted(t, "10.0.0.0/8", "fd00::/8")
	cases := []struct {
		name, peer, xff, realIP, want string
	}{
		{"untrusted peer ignores XFF", "203.0.113.9:1", "1.2.3.4", "", "203.0.113.9"},
		{"untrusted peer ignores X-Real-IP", "203.0.113.9:1", "", "1.2.3.4", "203.0.113.9"},
		{"trusted peer, single hop", "10.0.0.1:1", "198.51.100.7", "", "198.51.100.7"},
		{"trusted peer, skip trusted hops", "10.0.0.1:1", "198.51.100.7, 10.1.1.1", "", "198.51.100.7"},
		{"trusted peer, right-most untrusted wins", "10.0.0.1:1", "6.6.6.6, 198.51.100.7", "", "198.51.100.7"},
		{"trusted peer, all hops trusted", "10.0.0.1:1", "10.2.2.2, 10.1.1.1", "", "10.2.2.2"},
		{"trusted peer, malformed hop stops the walk", "10.0.0.1:1", "198.51.100.7, garbage, 10.1.1.1", "", "10.1.1.1"},
		{"trusted peer, X-Real-IP without XFF", "10.0.0.1:1", "", "198.51.100.8", "198.51.100.8"},
		{"trusted peer, invalid X-Real-IP", "10.0.0.1:1", "", "not-an-ip", "10.0.0.1"},
		{"IPv6 is canonicalised", "[fd00::1]:1", "2001:DB8:0:0::1", "", "2001:db8::1"},
		{"peer without port", "203.0.113.9", "", "", "203.0.113.9"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/", nil)
			req.RemoteAddr = tc.peer
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			if tc.realIP != "" {
				req.Header.Set("X-Real-IP", tc.realIP)
			}
			if got := clientIP(req, trusted); got != tc.want {
				t.Errorf("clientIP = %q, want %q", got, tc.want)
			}
		})
	}
}

// An actor bucket is a privilege (a separate, higher limit). Only the configured API key may
// earn one; before the fix every x-api-key value -- including random junk -- allocated a bucket,
// so an unauthenticated client could grow the actor map without bound.
func TestRateLimit_OnlyTheConfiguredKeyGetsAnActorBucket(t *testing.T) {
	rl := newRateLimiter(100, 60*time.Second, NewTrustedProxyCIDRs(), "the-real-key")
	h := rl.middleware(okHandler())
	for i := 0; i < 50; i++ {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = fmt.Sprintf("198.51.100.%d:1", i)
		req.Header.Set("x-api-key", fmt.Sprintf("junk-%d", i))
		h.ServeHTTP(httptest.NewRecorder(), req)
	}
	if n := rl.actors.len(); n != 0 {
		t.Fatalf("junk API keys allocated %d actor buckets, want 0", n)
	}

	// The configured key, presented either way APIKeyAuth accepts it, shares one bucket that
	// enforces the actor limit across IPs.
	rl.actorLimit = 2
	var codes []int
	for i := 0; i < 3; i++ {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = fmt.Sprintf("192.0.2.%d:1", i)
		if i%2 == 0 {
			req.Header.Set("x-api-key", "the-real-key")
		} else {
			req.Header.Set("Authorization", "Bearer the-real-key")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		codes = append(codes, rec.Code)
	}
	if codes[0] != http.StatusOK || codes[1] != http.StatusOK || codes[2] != http.StatusTooManyRequests {
		t.Fatalf("configured key across IPs: codes=%v, want [200 200 429]", codes)
	}
	if n := rl.actors.len(); n != 1 {
		t.Fatalf("configured key allocated %d actor buckets, want 1", n)
	}
}

// The IP table is bounded. When full, a NEW key is refused (fail closed, as the Rust limiter
// did) while keys already tracked keep their normal treatment; pruning stale buckets frees room.
func TestBucketTable_BoundedAndFailsClosedWhenFull(t *testing.T) {
	tbl := newBucketTable(2)
	now := time.Now()
	window := time.Minute
	for _, k := range []string{"a", "b"} {
		if res, _ := tbl.hit(k, 10, window, now); res != bucketAllowed {
			t.Fatalf("hit(%s) = %v, want allowed", k, res)
		}
	}
	if res, _ := tbl.hit("c", 10, window, now); res != bucketFull {
		t.Fatalf("hit(c) on a full table = %v, want full", res)
	}
	if res, _ := tbl.hit("a", 10, window, now); res != bucketAllowed {
		t.Fatalf("a tracked key was refused because the table is full: %v", res)
	}
	if n := tbl.len(); n != 2 {
		t.Fatalf("table grew past its cap: len=%d", n)
	}
	tbl.prune(now.Add(3 * window))
	if res, _ := tbl.hit("c", 10, window, now.Add(3*window)); res != bucketAllowed {
		t.Fatalf("hit(c) after prune = %v, want allowed", res)
	}
}

func TestRateLimit_FullTableAnswers429(t *testing.T) {
	rl := newRateLimiter(100, 60*time.Second, NewTrustedProxyCIDRs(), "")
	rl.ips = newBucketTable(1)
	h := rl.middleware(okHandler())
	codes := make([]int, 0, 2)
	for _, peer := range []string{"198.51.100.1:1", "198.51.100.2:1"} {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = peer
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		codes = append(codes, rec.Code)
	}
	if codes[0] != http.StatusOK || codes[1] != http.StatusTooManyRequests {
		t.Fatalf("codes=%v, want [200 429]", codes)
	}
}

// A rate-limit rejection must leave a structured trail, once per bucket per window, so an
// operator can tell who was throttled and whether forwarding headers were honoured.
func TestRateLimit_LogsOneStructuredEventPerWindow(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Logger
	log.Logger = zerolog.New(&buf)
	defer func() { log.Logger = prev }()

	h := RateLimitMiddleware(context.Background(), true, 1, 60, NewTrustedProxyCIDRs(), "")(okHandler())
	for i := 0; i < 4; i++ {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = "203.0.113.5:1"
		h.ServeHTTP(httptest.NewRecorder(), req)
	}
	out := buf.String()
	if got := strings.Count(out, `"event":"rate_limited"`); got != 1 {
		t.Fatalf("want exactly 1 rate_limited event for 3 rejections in one window, got %d:\n%s", got, out)
	}
	for _, want := range []string{`"scope":"ip"`, `"client_ip":"203.0.113.5"`, `"peer":"203.0.113.5"`} {
		if !strings.Contains(out, want) {
			t.Errorf("rate_limited event missing %s:\n%s", want, out)
		}
	}
}
