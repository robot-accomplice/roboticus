// Code organization: test file split by responsibility (~500-line cap).
package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// ---------------------------------------------------------------------------
// Update — WindowSizeMsg
// ---------------------------------------------------------------------------

func TestUpdate_WindowSizeMsg(t *testing.T) {
	m := NewModel()
	updated, cmd := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	model := asModel(t, updated)
	if model.width != 120 || model.height != 40 {
		t.Errorf("dimensions = %dx%d, want 120x40", model.width, model.height)
	}
	if cmd != nil {
		t.Error("WindowSizeMsg should not produce a command")
	}
}

// ---------------------------------------------------------------------------
// Update — sessionCreatedMsg
// ---------------------------------------------------------------------------

func TestUpdate_SessionCreatedMsg(t *testing.T) {
	m := NewModel()
	updated, cmd := m.Update(sessionCreatedMsg{sessionID: "abcdef1234567890"})
	model := asModel(t, updated)
	if model.sessionID != "abcdef1234567890" {
		t.Errorf("sessionID = %q", model.sessionID)
	}
	if model.status != StatusConnected {
		t.Errorf("status = %d, want StatusConnected", model.status)
	}
	if len(model.logs) == 0 {
		t.Error("should have logged session creation")
	}
	if !strings.Contains(model.logs[0], "abcdef12") {
		t.Errorf("log should contain truncated session ID, got %q", model.logs[0])
	}
	if cmd != nil {
		t.Error("sessionCreatedMsg should not produce a command")
	}
}

// ---------------------------------------------------------------------------
// Update — agentReplyMsg
// ---------------------------------------------------------------------------

func TestUpdate_AgentReplyMsg(t *testing.T) {
	m := NewModel()
	m.streaming = true
	m.height = 30
	updated, _ := m.Update(agentReplyMsg{role: "assistant", content: "I can help with that"})
	model := asModel(t, updated)
	if len(model.messages) != 1 {
		t.Fatalf("messages count = %d, want 1", len(model.messages))
	}
	if model.messages[0].Role != "assistant" {
		t.Errorf("role = %q, want assistant", model.messages[0].Role)
	}
	if model.messages[0].Content != "I can help with that" {
		t.Errorf("content = %q", model.messages[0].Content)
	}
	if model.streaming {
		t.Error("streaming should be false after reply")
	}
}

func TestUpdate_FrameworkReplyMsg(t *testing.T) {
	m := NewModel()
	m.streaming = true
	m.height = 30
	updated, _ := m.Update(agentReplyMsg{role: "framework", content: "Error: model route unavailable"})
	model := asModel(t, updated)
	if len(model.messages) != 1 {
		t.Fatalf("messages count = %d, want 1", len(model.messages))
	}
	if model.messages[0].Role != "framework" {
		t.Errorf("role = %q, want framework", model.messages[0].Role)
	}
	if model.streaming {
		t.Error("streaming should be false after framework reply")
	}
}

// ---------------------------------------------------------------------------
// Update — errorMsg
// ---------------------------------------------------------------------------

func TestUpdate_ErrorMsg(t *testing.T) {
	m := NewModel()
	m.streaming = true
	updated, _ := m.Update(errorMsg{err: fmt.Errorf("network timeout")})
	model := asModel(t, updated)
	if model.streaming {
		t.Error("streaming should be false after error")
	}
	if len(model.logs) == 0 {
		t.Fatal("should log the error")
	}
	if !strings.Contains(model.logs[0], "ERROR: network timeout") {
		t.Errorf("log = %q", model.logs[0])
	}
}

// ---------------------------------------------------------------------------
// Update — unknown msg (no-op)
// ---------------------------------------------------------------------------

func TestUpdate_UnknownMsg(t *testing.T) {
	m := NewModel()
	type customMsg struct{}
	updated, cmd := m.Update(customMsg{})
	model := asModel(t, updated)
	if model.focused != PanelInput {
		t.Error("unknown message should not change model state")
	}
	if cmd != nil {
		t.Error("unknown message should not produce a command")
	}
}
