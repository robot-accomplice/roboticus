package browser

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
)

// --- isRecoverable ---

func TestIsRecoverable(t *testing.T) {
	tests := []struct {
		errMsg string
		want   bool
	}{
		{"websocket closed", true},
		{"broken pipe", true},
		{"connection refused", true},
		{"timeout", false},
		{"", false},
		{"some random error", false},
		{"WEBSOCKET CLOSED", true},       // Rust parity: case-insensitive matching
		{"CDP read error", true},         // Rust parity: CDP disconnect signature
		{"cdp send failed", true},        // Rust parity: CDP send failure
		{"connection reset", true},       // Rust parity: TCP reset
		{"browser not started", false},   // precondition, not recoverable
		{"browser not running", false},   // precondition, not recoverable
		{"URL scheme is blocked", false}, // security denial, not recoverable
	}
	for _, tt := range tests {
		if got := isRecoverable(tt.errMsg); got != tt.want {
			t.Errorf("isRecoverable(%q) = %v, want %v", tt.errMsg, got, tt.want)
		}
	}
}

// --- isIdempotent ---

func TestIsIdempotent(t *testing.T) {
	// Read/observe kinds are safe to replay on socket recovery.
	idempotent := []ActionKind{
		ActionNavigate, ActionScreenshot, ActionPDF,
		ActionGetCookies, ActionReadPage, ActionGoBack, ActionGoForward, ActionReload,
	}
	for _, k := range idempotent {
		if !isIdempotent(k) {
			t.Errorf("isIdempotent(%q) should be true", k)
		}
	}

	// Actuation kinds must NOT be idempotent (RETRY-1): auto-replaying them on recovery re-fires an
	// approval-gated side effect below the approval layer. ActionEvaluate belongs here -- arbitrary
	// JS can submit a form or POST -- not in the idempotent set where it shipped through v1.6.0 HEAD.
	nonIdempotent := []ActionKind{
		ActionClick, ActionType, ActionSetFileInput, ActionEvaluate, ActionClearCookies,
	}
	for _, k := range nonIdempotent {
		if isIdempotent(k) {
			t.Errorf("isIdempotent(%q) should be false (actuation must not auto-replay)", k)
		}
	}

	// Unknown action kinds should not be idempotent.
	if isIdempotent(ActionKind("unknown_action")) {
		t.Error("unknown action kind should not be idempotent")
	}
}

// --- NewBrowserWithHTTP config defaults ---

func TestNewBrowserWithHTTP_AppliesDefaults(t *testing.T) {
	b := NewBrowserWithHTTP(BrowserConfig{}, nil)
	if b.cfg.CDPPort != DefaultCDPPort {
		t.Errorf("CDPPort = %d, want %d", b.cfg.CDPPort, DefaultCDPPort)
	}
	if b.cfg.TimeoutSeconds != DefaultTimeoutSeconds {
		t.Errorf("TimeoutSeconds = %d, want %d", b.cfg.TimeoutSeconds, DefaultTimeoutSeconds)
	}
	if b.client == nil {
		t.Error("client should not be nil when no HTTP client provided")
	}
}

func TestNewBrowserWithHTTP_PreservesCustomValues(t *testing.T) {
	b := NewBrowserWithHTTP(BrowserConfig{
		CDPPort:        1234,
		TimeoutSeconds: 60,
		Headless:       true,
		Enabled:        true,
		ExecutablePath: "/usr/bin/fake-chrome",
	}, nil)
	if b.cfg.CDPPort != 1234 {
		t.Errorf("CDPPort = %d, want 1234", b.cfg.CDPPort)
	}
	if b.cfg.TimeoutSeconds != 60 {
		t.Errorf("TimeoutSeconds = %d, want 60", b.cfg.TimeoutSeconds)
	}
	if !b.cfg.Headless {
		t.Error("Headless should be true")
	}
	if b.cfg.ExecutablePath != "/usr/bin/fake-chrome" {
		t.Errorf("ExecutablePath = %q", b.cfg.ExecutablePath)
	}
}

type mockDoer struct {
	doFunc func(req *http.Request) (*http.Response, error)
}

func (m *mockDoer) Do(req *http.Request) (*http.Response, error) {
	return m.doFunc(req)
}

func TestNewBrowserWithHTTP_UsesInjectedClient(t *testing.T) {
	mock := &mockDoer{doFunc: func(req *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("mock called")
	}}
	b := NewBrowserWithHTTP(BrowserConfig{}, mock)
	_, err := b.httpGet("http://localhost/test")
	if err == nil || err.Error() != "mock called" {
		t.Errorf("expected mock error, got: %v", err)
	}
}

// --- cdpURL ---

func TestCdpURL(t *testing.T) {
	tests := []struct {
		port int
		path string
		want string
	}{
		{9222, "/json/version", "http://127.0.0.1:9222/json/version"},
		{9222, "/json/list", "http://127.0.0.1:9222/json/list"},
		{8080, "", "http://127.0.0.1:8080"},
		{9222, "/json/new?about:blank", "http://127.0.0.1:9222/json/new?about:blank"},
	}
	for _, tt := range tests {
		b := NewBrowser(BrowserConfig{CDPPort: tt.port})
		got := b.cdpURL(tt.path)
		if got != tt.want {
			t.Errorf("cdpURL(%q) with port %d = %q, want %q", tt.path, tt.port, got, tt.want)
		}
	}
}

// --- CDPPort accessor ---

func TestBrowser_CDPPort(t *testing.T) {
	b := NewBrowser(BrowserConfig{CDPPort: 5555})
	if b.CDPPort() != 5555 {
		t.Errorf("CDPPort() = %d, want 5555", b.CDPPort())
	}
}

// --- ActionKind constants ---

func TestActionKind_AllDistinct(t *testing.T) {
	all := []ActionKind{
		ActionNavigate, ActionClick, ActionType, ActionScreenshot,
		ActionPDF, ActionEvaluate, ActionGetCookies, ActionClearCookies,
		ActionReadPage, ActionGoBack, ActionGoForward, ActionReload,
	}
	seen := make(map[ActionKind]bool, len(all))
	for _, k := range all {
		if seen[k] {
			t.Errorf("duplicate ActionKind: %q", k)
		}
		seen[k] = true
	}
	if len(seen) != 12 {
		t.Errorf("expected 12 distinct action kinds, got %d", len(seen))
	}
}

func TestActionKind_StringValues(t *testing.T) {
	tests := map[ActionKind]string{
		ActionNavigate:     "navigate",
		ActionClick:        "click",
		ActionType:         "type",
		ActionScreenshot:   "screenshot",
		ActionPDF:          "pdf",
		ActionEvaluate:     "evaluate",
		ActionGetCookies:   "get_cookies",
		ActionClearCookies: "clear_cookies",
		ActionReadPage:     "read_page",
		ActionGoBack:       "go_back",
		ActionGoForward:    "go_forward",
		ActionReload:       "reload",
	}
	for kind, want := range tests {
		if string(kind) != want {
			t.Errorf("ActionKind %v = %q, want %q", kind, string(kind), want)
		}
	}
}

// --- BrowserConfig struct ---

func TestBrowserConfig_ZeroValueDefaults(t *testing.T) {
	var cfg BrowserConfig
	if cfg.Enabled {
		t.Error("default Enabled should be false")
	}
	if cfg.Headless {
		t.Error("default Headless should be false")
	}
	if cfg.CDPPort != 0 {
		t.Errorf("default CDPPort should be 0, got %d", cfg.CDPPort)
	}
}

// --- Start/Stop idempotency without real browser ---

func TestBrowser_StopIdempotent(t *testing.T) {
	b := NewBrowser(BrowserConfig{})
	// Stopping a non-running browser multiple times should be fine.
	for i := 0; i < 3; i++ {
		if err := b.Stop(); err != nil {
			t.Errorf("stop iteration %d: %v", i, err)
		}
	}
}

// --- httpGet constructs correct request ---

func TestHttpGet_ConstructsRequest(t *testing.T) {
	var gotMethod string
	var gotURL string
	mock := &mockDoer{doFunc: func(req *http.Request) (*http.Response, error) {
		gotMethod = req.Method
		gotURL = req.URL.String()
		return &http.Response{
			StatusCode: 200,
			Body:       io.NopCloser(bytes.NewBufferString("{}")),
		}, nil
	}}
	b := NewBrowserWithHTTP(BrowserConfig{}, mock)
	_, _ = b.httpGet("http://127.0.0.1:9222/json/version")
	if gotMethod != http.MethodGet {
		t.Errorf("method = %q, want GET", gotMethod)
	}
	if gotURL != "http://127.0.0.1:9222/json/version" {
		t.Errorf("url = %q", gotURL)
	}
}

func TestHttpGet_InvalidURL(t *testing.T) {
	b := NewBrowser(BrowserConfig{})
	_, err := b.httpGet("://bad-url")
	if err == nil {
		t.Error("expected error for invalid URL")
	}
}

// --- BrowserAction JSON from external input ---

func TestBrowserAction_UnmarshalFromExternal(t *testing.T) {
	tests := []struct {
		name string
		json string
		want BrowserAction
	}{
		{
			name: "navigate",
			json: `{"kind":"navigate","url":"https://example.com"}`,
			want: BrowserAction{Kind: ActionNavigate, URL: "https://example.com"},
		},
		{
			name: "click",
			json: `{"kind":"click","selector":"#btn"}`,
			want: BrowserAction{Kind: ActionClick, Selector: "#btn"},
		},
		{
			name: "type",
			json: `{"kind":"type","selector":"#input","text":"hello"}`,
			want: BrowserAction{Kind: ActionType, Selector: "#input", Text: "hello"},
		},
		{
			name: "evaluate",
			json: `{"kind":"evaluate","script":"document.title"}`,
			want: BrowserAction{Kind: ActionEvaluate, Script: "document.title"},
		},
		{
			name: "screenshot",
			json: `{"kind":"screenshot"}`,
			want: BrowserAction{Kind: ActionScreenshot},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got BrowserAction
			if err := json.Unmarshal([]byte(tt.json), &got); err != nil {
				t.Fatal(err)
			}
			if got.Kind != tt.want.Kind || got.URL != tt.want.URL || got.Selector != tt.want.Selector || got.Text != tt.want.Text || got.Script != tt.want.Script {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

// --- Constants ---

func TestDefaultConstants(t *testing.T) {
	if DefaultCDPPort != 9222 {
		t.Errorf("DefaultCDPPort = %d", DefaultCDPPort)
	}
	if DefaultTimeoutSeconds != 30 {
		t.Errorf("DefaultTimeoutSeconds = %d", DefaultTimeoutSeconds)
	}
}
