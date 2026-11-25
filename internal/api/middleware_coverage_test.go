package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSecurityHeaders_AllHeaders(t *testing.T) {
	handler := SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	headers := map[string]string{
		"X-Frame-Options":        "DENY",
		"X-Content-Type-Options": "nosniff",
	}
	for k, v := range headers {
		got := rec.Header().Get(k)
		if got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if csp == "" {
		t.Error("Content-Security-Policy header missing")
	}
}

func TestBodyLimit_Enforcement(t *testing.T) {
	// The name says ENFORCEMENT. The previous body sent a nil body against a 10-byte limit, so it
	// never approached the limit it was named for and asserted nothing about it -- the middleware
	// could have been the identity function and this stayed green.
	handler := BodyLimit(10)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_, _ = w.Write(body)
	}))

	// Under the limit: passes through intact.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("POST", "/", strings.NewReader("12345")))
	if got := rec.Body.String(); got != "12345" {
		t.Errorf("a request under the limit was altered: got %q, want %q", got, "12345")
	}

	// Over the limit: the handler must not receive more than the cap. An unbounded read here is the
	// memory-exhaustion vector the middleware exists to close.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("POST", "/", strings.NewReader(strings.Repeat("x", 5000))))
	if got := rec.Body.Len(); got > 10 {
		t.Errorf("the handler read %d bytes through a 10-byte BodyLimit: the cap is not enforced", got)
	}
}

func TestRateLimitMiddleware_Disabled(t *testing.T) {
	handler := RateLimitMiddleware(context.Background(), false, 0, 0, nil, "")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("disabled rate limit should pass, got %d", rec.Code)
	}
}

func TestRateLimitMiddleware_Enabled(t *testing.T) {
	handler := RateLimitMiddleware(context.Background(), true, 2, 60, nil, "")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	for i := 0; i < 3; i++ {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = "10.0.0.1:1234"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if i < 2 && rec.Code != http.StatusOK {
			t.Errorf("request %d should pass, got %d", i, rec.Code)
		}
		if i == 2 && rec.Code != http.StatusTooManyRequests {
			t.Errorf("request %d should be rate limited, got %d", i, rec.Code)
		}
	}
}

func TestAPIKeyAuth_NoKey_Loopback(t *testing.T) {
	handler := APIKeyAuth("")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("loopback request with no key should pass, got %d", rec.Code)
	}
}

func TestAPIKeyAuth_NoKey_NonLoopback(t *testing.T) {
	handler := APIKeyAuth("")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "10.0.0.1:12345"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Errorf("non-loopback with no key should be forbidden, got %d", rec.Code)
	}
}

func TestAPIKeyAuth_ValidKey(t *testing.T) {
	handler := APIKeyAuth("secret123")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer secret123")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("valid key should pass, got %d", rec.Code)
	}
}

func TestAPIKeyAuth_InvalidKey(t *testing.T) {
	handler := APIKeyAuth("secret123")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("invalid key should return 401, got %d", rec.Code)
	}
}

func TestNewRequestLogger(t *testing.T) {
	// Just verify it doesn't panic.
	mw := NewRequestLogger()
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest("GET", "/test", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d", rec.Code)
	}
}

func TestEventBus_Basic(t *testing.T) {
	bus := NewEventBus(16)
	ch := bus.Subscribe()

	const payload = `{"type":"test","data":"hello"}`
	bus.Publish(payload)

	// A bus that accepts a publish and delivers nothing is the failure worth catching: every SSE
	// client would sit silent while the server believed it was broadcasting.
	select {
	case got := <-ch:
		if got != payload {
			t.Errorf("subscriber received %q, want %q", got, payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the subscriber received nothing; a published event never reached it")
	}

	// After unsubscribing, a further publish must NOT be delivered -- a leaked subscription is a
	// goroutine and a channel held for the life of the process.
	bus.Unsubscribe(ch)
	bus.Publish(payload)
	select {
	case _, open := <-ch:
		if open {
			t.Error("an unsubscribed channel still received an event: the subscription leaked")
		}
	case <-time.After(200 * time.Millisecond):
		// Nothing delivered: correct.
	}
}
