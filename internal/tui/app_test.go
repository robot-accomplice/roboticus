package tui

import (
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// NewModel
// ---------------------------------------------------------------------------

func TestNewModel(t *testing.T) {
	m := NewModel()
	if m.focused != PanelInput {
		t.Errorf("focused = %d, want PanelInput (%d)", m.focused, PanelInput)
	}
	if m.status != StatusConnecting {
		t.Errorf("status = %d, want StatusConnecting", m.status)
	}
	if len(m.messages) != 0 {
		t.Errorf("messages should be empty, got %d", len(m.messages))
	}
	if len(m.logs) != 0 {
		t.Errorf("logs should be empty, got %d", len(m.logs))
	}
}

// ---------------------------------------------------------------------------
// FocusedPanel constants
// ---------------------------------------------------------------------------

func TestFocusedPanelValues(t *testing.T) {
	if PanelInput != 0 {
		t.Errorf("PanelInput = %d, want 0", PanelInput)
	}
	if PanelChat != 1 {
		t.Errorf("PanelChat = %d, want 1", PanelChat)
	}
	if PanelLogs != 2 {
		t.Errorf("PanelLogs = %d, want 2", PanelLogs)
	}
}

// ---------------------------------------------------------------------------
// ConnectionStatus constants
// ---------------------------------------------------------------------------

func TestConnectionStatusValues(t *testing.T) {
	if StatusConnecting != 0 {
		t.Errorf("StatusConnecting = %d, want 0", StatusConnecting)
	}
	if StatusConnected != 1 {
		t.Errorf("StatusConnected = %d, want 1", StatusConnected)
	}
	if StatusDisconnected != 2 {
		t.Errorf("StatusDisconnected = %d, want 2", StatusDisconnected)
	}
}

// ---------------------------------------------------------------------------
// visibleMessages
// ---------------------------------------------------------------------------

func TestVisibleMessages(t *testing.T) {
	tests := []struct {
		height int
		want   int
	}{
		{0, 3},   // clamp to minimum 3
		{5, 3},   // 5-8 = -3, clamp to 3
		{8, 3},   // 8-8 = 0, clamp to 3
		{10, 3},  // 10-8 = 2, clamp to 3
		{11, 3},  // 11-8 = 3, exactly 3
		{12, 4},  // 12-8 = 4
		{20, 12}, // 20-8 = 12
		{50, 42}, // 50-8 = 42
	}
	for _, tt := range tests {
		got := visibleMessages(tt.height)
		if got != tt.want {
			t.Errorf("visibleMessages(%d) = %d, want %d", tt.height, got, tt.want)
		}
	}
}

// ---------------------------------------------------------------------------
// addLog
// ---------------------------------------------------------------------------

func TestModel_AddLog(t *testing.T) {
	m := NewModel()
	m.addLog("test log message")
	if len(m.logs) != 1 {
		t.Fatalf("logs count = %d, want 1", len(m.logs))
	}
	if !strings.Contains(m.logs[0], "test log message") {
		t.Errorf("log entry = %q, want it to contain %q", m.logs[0], "test log message")
	}
	// Verify timestamp prefix format [HH:MM:SS].
	if !strings.HasPrefix(m.logs[0], "[") {
		t.Errorf("log entry should start with '[', got %q", m.logs[0])
	}
}

func TestModel_AddLog_Multiple(t *testing.T) {
	m := NewModel()
	m.addLog("first")
	m.addLog("second")
	m.addLog("third")
	if len(m.logs) != 3 {
		t.Fatalf("logs count = %d, want 3", len(m.logs))
	}
	if !strings.Contains(m.logs[2], "third") {
		t.Errorf("third log = %q", m.logs[2])
	}
}

// ---------------------------------------------------------------------------
// View — zero dimensions
// ---------------------------------------------------------------------------

func TestModel_View_ZeroDimensions(t *testing.T) {
	m := NewModel()
	view := m.View()
	if view != "Initializing..." {
		t.Errorf("View with zero dims = %q, want %q", view, "Initializing...")
	}
}

// ---------------------------------------------------------------------------
// View — with dimensions set
// ---------------------------------------------------------------------------

func TestModel_View_WithDimensions(t *testing.T) {
	m := NewModel()
	m.width = 120
	m.height = 40
	view := m.View()
	if view == "Initializing..." {
		t.Error("View should render full layout when dimensions are set")
	}
	if view == "" {
		t.Error("View should not be empty")
	}
}

func TestModel_View_StatusBar_Connecting(t *testing.T) {
	m := NewModel()
	m.width = 100
	m.height = 30
	view := m.View()
	if !strings.Contains(view, "CONNECTING") {
		t.Error("status bar should show CONNECTING for initial state")
	}
}

func TestModel_View_StatusBar_Connected(t *testing.T) {
	m := NewModel()
	m.width = 100
	m.height = 30
	m.status = StatusConnected
	m.sessionID = "abcdef1234567890"
	view := m.View()
	if !strings.Contains(view, "CONNECTED") {
		t.Error("status bar should show CONNECTED")
	}
	if !strings.Contains(view, "session:abcdef12") {
		t.Errorf("status bar should show truncated session ID, got:\n%s", view)
	}
}

func TestModel_View_StatusBar_Disconnected(t *testing.T) {
	m := NewModel()
	m.width = 100
	m.height = 30
	m.status = StatusDisconnected
	view := m.View()
	if !strings.Contains(view, "DISCONNECTED") {
		t.Error("status bar should show DISCONNECTED")
	}
}

func TestModel_View_StreamingIndicator(t *testing.T) {
	m := NewModel()
	m.width = 100
	m.height = 30
	m.streaming = true
	view := m.View()
	if !strings.Contains(view, "thinking...") {
		t.Error("view should show thinking indicator when streaming")
	}
}

func TestModel_View_ChatMessages(t *testing.T) {
	m := NewModel()
	m.width = 100
	m.height = 30
	m.messages = []ChatMessage{
		{Role: "user", Content: "hello world", Timestamp: time.Now()},
		{Role: "assistant", Content: "hi there", Timestamp: time.Now()},
	}
	view := m.View()
	if !strings.Contains(view, "you: hello world") {
		t.Error("view should show user messages with 'you' role label")
	}
	if !strings.Contains(view, "assistant: hi there") {
		t.Error("view should show assistant messages")
	}
}

func TestModel_View_LogPanel(t *testing.T) {
	m := NewModel()
	m.width = 200 // wide enough for the log panel to not truncate
	m.height = 30
	m.addLog("conn ok")
	view := m.View()
	if !strings.Contains(view, "conn ok") {
		t.Errorf("view should render log messages, got:\n%s", view)
	}
}

func TestModel_View_InputCursor(t *testing.T) {
	m := NewModel()
	m.width = 100
	m.height = 30
	m.focused = PanelInput
	m.input = "hello"
	m.cursor = 5
	view := m.View()
	// When cursor is at end, a block cursor char is appended.
	if !strings.Contains(view, "\u2588") {
		t.Error("view should show block cursor character when input panel is focused")
	}
}

func TestModel_View_SmallHeight(t *testing.T) {
	m := NewModel()
	m.width = 80
	m.height = 5 // very small -- chatHeight should clamp to 3
	view := m.View()
	if view == "" || view == "Initializing..." {
		t.Error("view should render even with small height")
	}
}
