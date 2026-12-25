package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestServiceFallbackLogCarriesStableLLMField(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Logger
	log.Logger = zerolog.New(&buf).Level(zerolog.WarnLevel)
	defer func() { log.Logger = prev }()

	failClient := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("upstream unavailable")
	})}
	okClient := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		body := `{"id":"cmpl-1","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	svc, err := NewService(ServiceConfig{
		Providers: []Provider{
			{Name: "primary", URL: "http://primary.invalid/v1/chat/completions", Format: FormatOpenAI},
			{Name: "backup", URL: "http://backup.invalid/v1/chat/completions", Format: FormatOpenAI},
		},
		Primary:   "primary/m1",
		Fallbacks: []string{"backup/m2"},
	}, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.providers["primary"].httpClient = failClient
	svc.providers["backup"].httpClient = okClient

	resp, err := svc.Complete(context.Background(), &Request{
		Messages: []Message{{Role: "user", Content: "ping"}},
	})
	if err != nil {
		t.Fatalf("Complete with fallback failed: %v", err)
	}
	if resp == nil || resp.Provider != "backup" {
		t.Fatalf("expected backup provider to serve fallback, got %+v", resp)
	}

	found := false
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		if entry["llm"] == "primary/m1" && entry["provider"] == "primary" && entry["model"] == "m1" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected fallback warning log with llm=primary/m1, provider=primary, model=m1; got:\n%s", buf.String())
	}
}
