// Code organization: test file split by responsibility (~500-line cap).
package browser

import (
	"encoding/json"
	"testing"
)

// --- JSON round-trips for data types ---

func TestBrowserAction_JSON_RoundTrip(t *testing.T) {
	action := BrowserAction{
		Kind:     ActionNavigate,
		URL:      "https://example.com",
		Selector: "",
		Text:     "",
		Script:   "",
	}
	data, err := json.Marshal(action)
	if err != nil {
		t.Fatal(err)
	}
	var decoded BrowserAction
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Kind != ActionNavigate {
		t.Errorf("Kind = %q, want %q", decoded.Kind, ActionNavigate)
	}
	if decoded.URL != "https://example.com" {
		t.Errorf("URL = %q", decoded.URL)
	}
}

func TestBrowserAction_JSON_AllFields(t *testing.T) {
	action := BrowserAction{
		Kind:     ActionType,
		URL:      "http://test.com",
		Selector: "#name",
		Text:     "John",
		Script:   "alert(1)",
	}
	data, err := json.Marshal(action)
	if err != nil {
		t.Fatal(err)
	}
	var decoded BrowserAction
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Kind != ActionType || decoded.Selector != "#name" || decoded.Text != "John" {
		t.Errorf("decoded = %+v", decoded)
	}
}

func TestBrowserAction_JSON_OmitsEmpty(t *testing.T) {
	action := BrowserAction{Kind: ActionScreenshot}
	data, err := json.Marshal(action)
	if err != nil {
		t.Fatal(err)
	}
	// URL, Selector, Text, Script should be omitted.
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["url"]; ok {
		t.Error("url should be omitted when empty")
	}
	if _, ok := m["selector"]; ok {
		t.Error("selector should be omitted when empty")
	}
}

func TestActionResult_JSON_RoundTrip(t *testing.T) {
	r := ActionResult{
		Success: true,
		Action:  ActionScreenshot,
		Data:    json.RawMessage(`{"data_base64":"abc"}`),
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var decoded ActionResult
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.Success || decoded.Action != ActionScreenshot {
		t.Errorf("decoded = %+v", decoded)
	}
}

func TestActionResult_JSON_WithError(t *testing.T) {
	r := ActionResult{
		Success: false,
		Action:  ActionNavigate,
		Error:   "browser not running",
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var decoded ActionResult
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Success {
		t.Error("should not be success")
	}
	if decoded.Error != "browser not running" {
		t.Errorf("error = %q", decoded.Error)
	}
}

func TestPageInfo_JSON(t *testing.T) {
	p := PageInfo{ID: "abc-123", URL: "https://example.com", Title: "Test Page"}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var decoded PageInfo
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.ID != "abc-123" || decoded.URL != "https://example.com" || decoded.Title != "Test Page" {
		t.Errorf("decoded = %+v", decoded)
	}
}

func TestScreenshotResult_JSON(t *testing.T) {
	s := ScreenshotResult{DataBase64: "iVBOR...", Format: "png", Width: 1920, Height: 1080}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var decoded ScreenshotResult
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Format != "png" || decoded.Width != 1920 || decoded.Height != 1080 {
		t.Errorf("decoded = %+v", decoded)
	}
}

func TestPageContent_JSON(t *testing.T) {
	pc := PageContent{URL: "https://example.com", Title: "Example", Text: "Hello World", HTMLLength: 500}
	data, err := json.Marshal(pc)
	if err != nil {
		t.Fatal(err)
	}
	var decoded PageContent
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Text != "Hello World" || decoded.HTMLLength != 500 {
		t.Errorf("decoded = %+v", decoded)
	}
}

// --- CdpTarget JSON parsing ---

func TestCdpTarget_JSON(t *testing.T) {
	raw := `{"id":"abc","url":"https://example.com","title":"Example","type":"page","webSocketDebuggerUrl":"ws://127.0.0.1:9222/devtools/page/abc"}`
	var target CdpTarget
	if err := json.Unmarshal([]byte(raw), &target); err != nil {
		t.Fatal(err)
	}
	if target.ID != "abc" {
		t.Errorf("ID = %q", target.ID)
	}
	if target.Type != "page" {
		t.Errorf("Type = %q", target.Type)
	}
	if target.WebSocketDebuggerURL != "ws://127.0.0.1:9222/devtools/page/abc" {
		t.Errorf("WebSocketDebuggerURL = %q", target.WebSocketDebuggerURL)
	}
}
