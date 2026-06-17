// Code organization: test file split by responsibility (~500-line cap).
package browser

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// --- FindPageTarget with mock HTTP server ---

func TestFindPageTarget_Success(t *testing.T) {
	targets := []CdpTarget{
		{ID: "bg", URL: "", Title: "", Type: "background_page", WebSocketDebuggerURL: "ws://x"},
		{ID: "page1", URL: "https://example.com", Title: "Example", Type: "page", WebSocketDebuggerURL: "ws://127.0.0.1:9222/devtools/page/page1"},
	}
	data, _ := json.Marshal(targets)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	target, err := FindPageTarget(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if target.ID != "page1" {
		t.Errorf("target ID = %q, want page1", target.ID)
	}
	if target.Type != "page" {
		t.Errorf("target type = %q", target.Type)
	}
}

func TestFindPageTarget_NoPageTargets(t *testing.T) {
	targets := []CdpTarget{
		{ID: "bg", Type: "background_page", WebSocketDebuggerURL: "ws://x"},
		{ID: "sw", Type: "service_worker", WebSocketDebuggerURL: "ws://y"},
	}
	data, _ := json.Marshal(targets)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	_, err := FindPageTarget(srv.URL)
	if err == nil {
		t.Error("expected error when no page targets")
	}
}

func TestFindPageTarget_PageWithoutWSURL(t *testing.T) {
	// A page target with empty WebSocketDebuggerURL should be skipped.
	targets := []CdpTarget{
		{ID: "p", Type: "page", WebSocketDebuggerURL: ""},
	}
	data, _ := json.Marshal(targets)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	_, err := FindPageTarget(srv.URL)
	if err == nil {
		t.Error("expected error when page target has no ws URL")
	}
}

func TestFindPageTarget_InvalidJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv.Close()

	_, err := FindPageTarget(srv.URL)
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestFindPageTarget_ConnectionRefused(t *testing.T) {
	_, err := FindPageTarget("http://127.0.0.1:1") // nothing listening
	if err == nil {
		t.Error("expected error for unreachable server")
	}
}

// --- ListTargets with mock HTTP client ---

func TestListTargets_Success(t *testing.T) {
	respBody := `[
		{"id":"p1","url":"https://a.com","title":"A","type":"page"},
		{"id":"bg1","url":"","title":"","type":"background_page"},
		{"id":"p2","url":"https://b.com","title":"B","type":"page"}
	]`

	mock := &mockDoer{doFunc: func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Body:       io.NopCloser(bytes.NewBufferString(respBody)),
		}, nil
	}}
	b := NewBrowserWithHTTP(BrowserConfig{CDPPort: 9222}, mock)
	b.running = true

	pages, err := b.ListTargets()
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 2 {
		t.Fatalf("got %d pages, want 2", len(pages))
	}
	if pages[0].ID != "p1" || pages[1].ID != "p2" {
		t.Errorf("pages = %+v", pages)
	}
}

func TestListTargets_NoPages(t *testing.T) {
	respBody := `[{"id":"bg1","url":"","title":"","type":"background_page"}]`
	mock := &mockDoer{doFunc: func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Body:       io.NopCloser(bytes.NewBufferString(respBody)),
		}, nil
	}}
	b := NewBrowserWithHTTP(BrowserConfig{CDPPort: 9222}, mock)
	b.running = true

	pages, err := b.ListTargets()
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 0 {
		t.Errorf("expected 0 pages, got %d", len(pages))
	}
}

func TestListTargets_HTTPError(t *testing.T) {
	mock := &mockDoer{doFunc: func(req *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("connection refused")
	}}
	b := NewBrowserWithHTTP(BrowserConfig{CDPPort: 9222}, mock)
	b.running = true

	_, err := b.ListTargets()
	if err == nil {
		t.Error("expected error on HTTP failure")
	}
}

func TestListTargets_InvalidJSON(t *testing.T) {
	mock := &mockDoer{doFunc: func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Body:       io.NopCloser(bytes.NewBufferString("not json")),
		}, nil
	}}
	b := NewBrowserWithHTTP(BrowserConfig{CDPPort: 9222}, mock)
	b.running = true

	_, err := b.ListTargets()
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}
