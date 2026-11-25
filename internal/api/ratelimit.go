package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

// Bucket-table caps, carried over from the Rust limiter (MAX_DISTINCT_IPS). Without a cap, a
// client that can vary its key (spoofed headers, rotated source addresses) grows the table without
// bound. When the IP table is full a NEW client is refused (fail closed); clients already tracked
// keep their normal treatment, and the periodic cleanup frees room as windows expire.
const maxTrackedIPs = 10_000

// actorRequestsPerWindow is the default per-actor (API key) limit, higher than per-IP.
const actorRequestsPerWindow = 5000

type rateBucket struct {
	count       int
	windowStart time.Time
	reported    bool // a rejection in this window has already been logged
}

type bucketResult int

const (
	bucketAllowed bucketResult = iota
	bucketLimited              // the key is over its limit for this window
	bucketFull                 // the key is new and the table is at its cap
)

// bucketTable is a fixed-window counter per key, bounded to max keys.
type bucketTable struct {
	mu           sync.Mutex
	m            map[string]*rateBucket
	max          int
	fullReported bool // the table-full condition has been logged since the last prune
}

func newBucketTable(maxKeys int) *bucketTable {
	return &bucketTable{m: make(map[string]*rateBucket), max: maxKeys}
}

// hit counts one request for key. firstReport is true the first time a key is rejected in a
// window (or the first time the table is found full), so callers log once, not per request.
func (t *bucketTable) hit(key string, limit int, window time.Duration, now time.Time) (res bucketResult, firstReport bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	b, ok := t.m[key]
	if !ok {
		if len(t.m) >= t.max {
			firstReport = !t.fullReported
			t.fullReported = true
			return bucketFull, firstReport
		}
		b = &rateBucket{windowStart: now}
		t.m[key] = b
	}
	if now.Sub(b.windowStart) >= window {
		*b = rateBucket{windowStart: now}
	}
	b.count++
	if b.count <= limit {
		return bucketAllowed, false
	}
	firstReport = !b.reported
	b.reported = true
	return bucketLimited, firstReport
}

// prune drops buckets whose window started before cutoff.
func (t *bucketTable) prune(cutoff time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, b := range t.m {
		if b.windowStart.Before(cutoff) {
			delete(t.m, k)
		}
	}
	if len(t.m) < t.max {
		t.fullReported = false
	}
}

func (t *bucketTable) len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.m)
}

// rateLimiter enforces a per-client-IP limit and, for the configured API key only, a per-actor
// limit. The client IP comes from forwarding headers only when the TCP peer is a trusted proxy.
type rateLimiter struct {
	ipLimit    int
	actorLimit int
	window     time.Duration
	trusted    *TrustedProxyCIDRs
	apiKey     string
	ips        *bucketTable
	actors     *bucketTable
}

func newRateLimiter(ipLimit int, window time.Duration, trusted *TrustedProxyCIDRs, apiKey string) *rateLimiter {
	if trusted == nil {
		trusted = NewTrustedProxyCIDRs()
	}
	return &rateLimiter{
		ipLimit:    ipLimit,
		actorLimit: actorRequestsPerWindow,
		window:     window,
		trusted:    trusted,
		apiKey:     apiKey,
		ips:        newBucketTable(maxTrackedIPs),
		// Only the configured key can earn an actor bucket, so the table holds at most one.
		actors: newBucketTable(1),
	}
}

// RateLimitMiddleware returns chi-compatible middleware that enforces per-IP and per-actor rate limits.
// Uses a fixed-window algorithm: each client IP gets requestsPerWindow requests per windowSeconds window.
// Forwarding headers (X-Forwarded-For, X-Real-IP) are honoured only from a peer inside trusted.
// A request that presents apiKey (the key APIKeyAuth enforces) also counts against one per-actor
// bucket with a higher limit; any other presented key earns nothing. Empty apiKey disables the
// actor limit. The background cleanup goroutine exits when ctx is cancelled.
func RateLimitMiddleware(ctx context.Context, enabled bool, requestsPerWindow, windowSeconds int, trusted *TrustedProxyCIDRs, apiKey string) func(http.Handler) http.Handler {
	if !enabled || requestsPerWindow <= 0 {
		return func(next http.Handler) http.Handler { return next }
	}

	window := time.Duration(windowSeconds) * time.Second
	if window <= 0 {
		window = 60 * time.Second
	}
	rl := newRateLimiter(requestsPerWindow, window, trusted, apiKey)

	// Background cleanup of stale buckets every 5 minutes — exits when context cancels.
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				cutoff := time.Now().Add(-2 * window)
				rl.ips.prune(cutoff)
				rl.actors.prune(cutoff)
			case <-ctx.Done():
				return
			}
		}
	}()

	return rl.middleware
}

func (rl *rateLimiter) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := time.Now()
		ip := clientIP(r, rl.trusted)
		if res, first := rl.ips.hit(ip, rl.ipLimit, rl.window, now); res != bucketAllowed {
			scope := "ip"
			if res == bucketFull {
				scope = "capacity"
			}
			rl.reject(w, r, ip, scope, first, `{"error":"rate limit exceeded"}`)
			return
		}
		if rl.apiKey != "" {
			if key := presentedAPIKey(r); key != "" && subtle.ConstantTimeCompare([]byte(key), []byte(rl.apiKey)) == 1 {
				if res, first := rl.actors.hit(hashAPIKey(key), rl.actorLimit, rl.window, now); res != bucketAllowed {
					rl.reject(w, r, ip, "actor", first, `{"error":"rate limit exceeded (actor)"}`)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// reject answers 429 and, once per bucket per window, records who was throttled and from which
// peer, so an operator can see whether forwarding headers were honoured for the decision.
func (rl *rateLimiter) reject(w http.ResponseWriter, r *http.Request, ip, scope string, logIt bool, body string) {
	if logIt {
		log.Warn().
			Str("event", "rate_limited").
			Str("scope", scope).
			Str("client_ip", ip).
			Str("peer", peerIP(r)).
			Str("path", r.URL.Path).
			Dur("window", rl.window).
			Msg("request rate-limited")
	}
	w.Header().Set("Retry-After", "60")
	http.Error(w, body, http.StatusTooManyRequests)
}

// hashAPIKey produces a hex-encoded SHA-256 hash of the API key for use as a bucket key.
func hashAPIKey(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

// GlobalCapacityTier defines tiered global rate limits that apply across all clients.
type GlobalCapacityTier struct {
	Name              string `json:"name"`
	MaxRequestsPerSec int    `json:"max_requests_per_sec"`
	BurstSize         int    `json:"burst_size"`
}

var defaultGlobalTiers = []GlobalCapacityTier{
	{Name: "free", MaxRequestsPerSec: 10, BurstSize: 20},
	{Name: "standard", MaxRequestsPerSec: 100, BurstSize: 200},
	{Name: "premium", MaxRequestsPerSec: 1000, BurstSize: 2000},
}

// GlobalCapacity returns the default global capacity tiers.
func GlobalCapacity() []GlobalCapacityTier {
	result := make([]GlobalCapacityTier, len(defaultGlobalTiers))
	copy(result, defaultGlobalTiers)
	return result
}

// GlobalCapacityForTier returns the tier config by name, or the free tier if not found.
func GlobalCapacityForTier(name string) GlobalCapacityTier {
	for _, t := range defaultGlobalTiers {
		if t.Name == name {
			return t
		}
	}
	return defaultGlobalTiers[0] // default to free
}

// writeRateLimitHeaders adds RFC 6585 compliant rate limit headers to a response.
// X-RateLimit-Limit, X-RateLimit-Remaining, X-RateLimit-Reset, and Retry-After.
func writeRateLimitHeaders(w http.ResponseWriter, limit, remaining int, resetAt time.Time) {
	w.Header().Set("X-RateLimit-Limit", strconv.Itoa(limit))
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
	w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(resetAt.Unix(), 10))
	if remaining <= 0 {
		retryAfter := int(time.Until(resetAt).Seconds())
		if retryAfter < 1 {
			retryAfter = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
	}
}

// TrustedProxyCIDRs validates and stores trusted proxy CIDR ranges.
type TrustedProxyCIDRs struct {
	mu   sync.RWMutex
	nets []*net.IPNet
}

// NewTrustedProxyCIDRs creates an empty trusted proxy set.
func NewTrustedProxyCIDRs() *TrustedProxyCIDRs {
	return &TrustedProxyCIDRs{}
}

// SetTrustedProxyCIDRs parses and validates CIDR strings, replacing the current set.
// Returns an error if any CIDR string is invalid.
func (tp *TrustedProxyCIDRs) SetTrustedProxyCIDRs(cidrs []string) error {
	var nets []*net.IPNet
	for _, cidr := range cidrs {
		_, ipNet, err := net.ParseCIDR(cidr)
		if err != nil {
			return fmt.Errorf("invalid CIDR %q: %w", cidr, err)
		}
		nets = append(nets, ipNet)
	}
	tp.mu.Lock()
	tp.nets = nets
	tp.mu.Unlock()
	return nil
}

// IsTrusted checks if the given IP is within any trusted CIDR range.
func (tp *TrustedProxyCIDRs) IsTrusted(ip string) bool {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}
	tp.mu.RLock()
	defer tp.mu.RUnlock()
	for _, n := range tp.nets {
		if n.Contains(parsed) {
			return true
		}
	}
	return false
}

// CIDRCount returns the number of configured trusted CIDRs.
func (tp *TrustedProxyCIDRs) CIDRCount() int {
	tp.mu.RLock()
	defer tp.mu.RUnlock()
	return len(tp.nets)
}

// ThrottleSnapshot captures rate limit state for admin reporting.
type ThrottleSnapshot struct {
	Timestamp        time.Time `json:"timestamp"`
	ActiveBuckets    int       `json:"active_buckets"`
	TotalRequests    int64     `json:"total_requests"`
	RejectedRequests int64     `json:"rejected_requests"`
	TopOffenders     []string  `json:"top_offenders,omitempty"`
}

// peerIP returns the canonical address of the TCP peer.
func peerIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return host
}

// clientIP returns the address the rate limiter keys on.
//
// Forwarding headers are client-writable, so they are believed only when the TCP peer is a
// trusted proxy. X-Forwarded-For is then walked right to left: each trusted proxy appends the
// address it received from, so the right-most untrusted hop is the real client and anything to
// its left may be forged. A malformed hop stops the walk at the nearest address already proven.
// X-Real-IP is used only from a trusted peer that sent no X-Forwarded-For.
func clientIP(r *http.Request, trusted *TrustedProxyCIDRs) string {
	peer := peerIP(r)
	if !trusted.IsTrusted(peer) {
		return peer
	}
	if xff := strings.Join(r.Header.Values("X-Forwarded-For"), ","); xff != "" {
		nearest := peer
		hops := strings.Split(xff, ",")
		for i := len(hops) - 1; i >= 0; i-- {
			ip := net.ParseIP(strings.TrimSpace(hops[i]))
			if ip == nil {
				return nearest
			}
			nearest = ip.String()
			if !trusted.IsTrusted(nearest) {
				return nearest
			}
		}
		return nearest
	}
	if ip := net.ParseIP(strings.TrimSpace(r.Header.Get("X-Real-IP"))); ip != nil {
		return ip.String()
	}
	return peer
}
