// Code organization: test file split by responsibility (~500-line cap).

package channel

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// a2a.go -- DecryptInbound, CleanupExpired, evictOldestSession, PlatformName, Send
// ---------------------------------------------------------------------------

func TestA2AAdapter_DecryptInbound(t *testing.T) {
	a, err := NewA2AAdapter(A2AConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if a.PlatformName() != "a2a" {
		t.Fatal("wrong platform name")
	}

	peer, _ := NewA2AAdapter(A2AConfig{})
	if err := a.EstablishSession("peer1", peer.PublicKeyHex(), "nonce1"); err != nil {
		t.Fatal(err)
	}

	a.mu.Lock()
	session := a.sessions["peer1"]
	ct, err := a.encrypt(session.sessionKey, []byte("secret message"))
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	if err := a.DecryptInbound("peer1", ct); err != nil {
		t.Fatalf("decrypt: %v", err)
	}

	msg, _ := a.Recv(context.Background())
	if msg == nil || msg.Content != "secret message" {
		t.Fatal("expected decrypted message")
	}
}

func TestA2AAdapter_DecryptInbound_NoSession(t *testing.T) {
	a, _ := NewA2AAdapter(A2AConfig{})
	if err := a.DecryptInbound("unknown-peer", []byte("data")); err == nil {
		t.Fatal("expected error for missing session")
	}
}

func TestA2AAdapter_Send_NoSession(t *testing.T) {
	a, _ := NewA2AAdapter(A2AConfig{})
	err := a.Send(context.Background(), OutboundMessage{RecipientID: "no-peer", Content: "hi"})
	if err == nil {
		t.Fatal("expected error for missing session")
	}
}

func TestA2AAdapter_Send_TooLarge(t *testing.T) {
	a, _ := NewA2AAdapter(A2AConfig{MaxMessageSize: 10})
	peer, _ := NewA2AAdapter(A2AConfig{})
	_ = a.EstablishSession("peer1", peer.PublicKeyHex(), "nonce1")

	err := a.Send(context.Background(), OutboundMessage{
		RecipientID: "peer1",
		Content:     strings.Repeat("x", 100),
	})
	if err == nil {
		t.Fatal("expected error for oversized message")
	}
}

func TestA2AAdapter_Send_Success(t *testing.T) {
	a, _ := NewA2AAdapter(A2AConfig{})
	peer, _ := NewA2AAdapter(A2AConfig{})
	_ = a.EstablishSession("peer1", peer.PublicKeyHex(), "nonce1")

	err := a.Send(context.Background(), OutboundMessage{
		RecipientID: "peer1",
		Content:     "hello peer",
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
}

func TestA2AAdapter_CleanupExpired(t *testing.T) {
	a, _ := NewA2AAdapter(A2AConfig{SessionTimeout: 1, NonceTTL: 1})
	peer, _ := NewA2AAdapter(A2AConfig{})
	_ = a.EstablishSession("peer1", peer.PublicKeyHex(), "nonce1")

	a.mu.Lock()
	a.sessions["peer1"].lastActive = time.Now().Add(-10 * time.Second)
	a.seenNonces["nonce1"] = time.Now().Add(-10 * time.Second)
	a.mu.Unlock()

	a.CleanupExpired()

	a.mu.Lock()
	if len(a.sessions) != 0 {
		t.Errorf("expected 0 sessions, got %d", len(a.sessions))
	}
	if len(a.seenNonces) != 0 {
		t.Errorf("expected 0 nonces, got %d", len(a.seenNonces))
	}
	a.mu.Unlock()
}

func TestA2AAdapter_EvictOldestSession(t *testing.T) {
	a, _ := NewA2AAdapter(A2AConfig{MaxSessions: 2})
	peer1, _ := NewA2AAdapter(A2AConfig{})
	peer2, _ := NewA2AAdapter(A2AConfig{})
	peer3, _ := NewA2AAdapter(A2AConfig{})

	_ = a.EstablishSession("p1", peer1.PublicKeyHex(), "n1")
	_ = a.EstablishSession("p2", peer2.PublicKeyHex(), "n2")
	// Set lastActive explicitly to clearly-ordered timestamps so LRU eviction is
	// deterministic — relying on wall-clock spacing ties under coarse timer
	// resolution (e.g. ~15ms on Windows) and makes eviction nondeterministic.
	now := time.Now()
	a.mu.Lock()
	a.sessions["p1"].lastActive = now.Add(-2 * time.Second)
	a.sessions["p2"].lastActive = now.Add(-1 * time.Second)
	a.mu.Unlock()

	_ = a.EstablishSession("p3", peer3.PublicKeyHex(), "n3")

	a.mu.Lock()
	_, hasP1 := a.sessions["p1"]
	_, hasP3 := a.sessions["p3"]
	a.mu.Unlock()

	if hasP1 {
		t.Error("p1 should have been evicted")
	}
	if !hasP3 {
		t.Error("p3 should be present")
	}
}

func TestA2AAdapter_RateLimit(t *testing.T) {
	a, _ := NewA2AAdapter(A2AConfig{RateLimitPerPeer: 2})
	peer, _ := NewA2AAdapter(A2AConfig{})

	_ = a.EstablishSession("p1", peer.PublicKeyHex(), "n1")
	_ = a.EstablishSession("p1", peer.PublicKeyHex(), "n2")
	err := a.EstablishSession("p1", peer.PublicKeyHex(), "n3")
	if err == nil {
		t.Fatal("expected rate limit error")
	}
}

func TestA2AAdapter_NonceReplay(t *testing.T) {
	a, _ := NewA2AAdapter(A2AConfig{})
	peer, _ := NewA2AAdapter(A2AConfig{})
	_ = a.EstablishSession("p1", peer.PublicKeyHex(), "nonce-once")
	if err := a.EstablishSession("p1", peer.PublicKeyHex(), "nonce-once"); err == nil {
		t.Fatal("expected nonce replay error")
	}
}

// ---------------------------------------------------------------------------
// dkim.go -- Verify with signature present (DNS lookup will fail = temperror)
// ---------------------------------------------------------------------------

func TestDKIMVerifier_SignaturePresent_DNSFail(t *testing.T) {
	v := NewDKIMVerifier(true)
	raw := "DKIM-Signature: v=1; a=rsa-sha256; d=nonexistent-domain-test.invalid; s=selector1; b=abc123base64;\nFrom: test@example.com\n"
	result := v.Verify(raw)
	if !result.HasSignature {
		t.Fatal("should detect signature")
	}
	if result.Status != "temperror" {
		t.Errorf("status = %q, want temperror", result.Status)
	}
}

func TestExtractDKIMSignature_IncompleteTags(t *testing.T) {
	sig := extractDKIMSignature("DKIM-Signature: v=1; a=rsa-sha256; d=example.com;\n")
	if sig != nil {
		t.Fatal("expected nil when required tags (s, b) missing")
	}
}

func TestCheckIP_SpecificRanges(t *testing.T) {
	tests := []struct {
		ip      string
		blocked bool
	}{
		{"127.0.0.1", true},
		{"10.0.0.1", true},
		{"172.16.0.1", true},
		{"172.31.255.255", true},
		{"172.15.0.1", false},
		{"172.32.0.1", false},
		{"192.168.1.1", true},
		{"169.254.169.254", true},
		{"8.8.8.8", false},
		{"1.1.1.1", false},
	}
	for _, tt := range tests {
		ip := net.ParseIP(tt.ip)
		err := checkIP(ip)
		if tt.blocked && err == nil {
			t.Errorf("checkIP(%s) should be blocked", tt.ip)
		}
		if !tt.blocked && err != nil {
			t.Errorf("checkIP(%s) should be allowed: %v", tt.ip, err)
		}
	}
}

// ---------------------------------------------------------------------------
// web.go -- PlatformName
// ---------------------------------------------------------------------------

func TestWebAdapter_PlatformNameCoverage(t *testing.T) {
	a := NewWebAdapter(WebConfig{})
	if a.PlatformName() != "web" {
		t.Fatalf("expected web, got %s", a.PlatformName())
	}
}
