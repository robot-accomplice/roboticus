package routes

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"roboticus/internal/core"
)

var bgCtx = context.Background()

func testConfig() *core.Config {
	c := core.DefaultConfig()
	return &c
}

func jsonBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}
	return body
}

// --- Helpers tests ---

func TestParseIntParam(t *testing.T) {
	tests := []struct {
		query    string
		key      string
		fallback int
		want     int
	}{
		{"", "limit", 50, 50},
		{"limit=10", "limit", 50, 10},
		{"limit=abc", "limit", 50, 50},
		{"limit=-1", "limit", 50, 50},
		{"limit=0", "limit", 50, 50},
	}
	for _, tt := range tests {
		req := httptest.NewRequest("GET", "/?"+tt.query, nil)
		got := parseIntParam(req, tt.key, tt.fallback)
		if got != tt.want {
			t.Errorf("parseIntParam(%q, %q, %d) = %d, want %d", tt.query, tt.key, tt.fallback, got, tt.want)
		}
	}
}

func TestParsePeriodHours(t *testing.T) {
	tests := []struct {
		input string
		want  int
	}{
		{"", 24},
		{"24h", 24},
		{"7d", 168},
		{"48", 48},
		{"abc", 24},
	}
	for _, tt := range tests {
		got := parsePeriodHours(tt.input, 24)
		if got != tt.want {
			t.Errorf("parsePeriodHours(%q) = %d, want %d", tt.input, got, tt.want)
		}
	}
}
