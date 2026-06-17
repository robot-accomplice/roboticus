// Code organization: test file split by responsibility (~500-line cap).
package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// ---------------------------------------------------------------------------
// createSession command
// ---------------------------------------------------------------------------

func TestCreateSession_UsesLocalRunner(t *testing.T) {
	runner := &fakeTUIRunner{sessionID: "session-123456"}
	m := NewModelWithRunner(runner)
	cmd := m.createSession()
	msg := cmd()
	created, ok := msg.(sessionCreatedMsg)
	if !ok {
		t.Fatalf("expected sessionCreatedMsg, got %T", msg)
	}
	if created.sessionID != "session-123456" {
		t.Fatalf("sessionID = %q", created.sessionID)
	}
	if runner.createCalls != 1 {
		t.Fatalf("createCalls = %d", runner.createCalls)
	}
}

// ---------------------------------------------------------------------------
// sendMessage command
// ---------------------------------------------------------------------------

func TestSendMessage_UsesLocalRunner(t *testing.T) {
	runner := &fakeTUIRunner{reply: RunnerResponse{Role: "assistant", Content: "hello from local pipeline"}}
	m := NewModelWithRunner(runner)
	m.sessionID = "sess-1"
	cmd := m.sendMessage("hello bot")
	msg := cmd()
	reply, ok := msg.(agentReplyMsg)
	if !ok {
		t.Fatalf("expected agentReplyMsg, got %T", msg)
	}
	if reply.role != "assistant" || reply.content != "hello from local pipeline" {
		t.Fatalf("reply = %+v", reply)
	}
	if runner.lastSessionID != "sess-1" || runner.lastContent != "hello bot" {
		t.Fatalf("runner call = session %q content %q", runner.lastSessionID, runner.lastContent)
	}
}

func TestSendMessage_LocalRunnerFailureRendersError(t *testing.T) {
	runner := &fakeTUIRunner{err: fmt.Errorf("model route unavailable")}
	m := NewModelWithRunner(runner)
	m.sessionID = "sess-1"
	msg := m.sendMessage("hello bot")()
	got, ok := msg.(errorMsg)
	if !ok {
		t.Fatalf("expected errorMsg, got %T", msg)
	}
	if !strings.Contains(got.err.Error(), "model route unavailable") {
		t.Fatalf("err = %v", got.err)
	}
}

// ---------------------------------------------------------------------------
// ChatMessage struct
// ---------------------------------------------------------------------------

func TestChatMessage_Fields(t *testing.T) {
	now := time.Now()
	msg := ChatMessage{Role: "user", Content: "hello", Timestamp: now}
	if msg.Role != "user" || msg.Content != "hello" || msg.Timestamp != now {
		t.Errorf("ChatMessage fields not set correctly: %+v", msg)
	}
}

// ---------------------------------------------------------------------------
// Complex scenario: full conversation flow
// ---------------------------------------------------------------------------

func TestFullConversationFlow(t *testing.T) {
	m := NewModel()
	m.width = 100
	m.height = 30

	// 1. Receive session.
	updated, _ := m.Update(sessionCreatedMsg{sessionID: "session-12345678"})
	m = asModel(t, updated)
	if m.status != StatusConnected {
		t.Fatal("should be connected")
	}

	// 2. Type a message.
	m.focused = PanelInput
	for _, ch := range "hi" {
		updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{ch}})
		m = asModel(t, updated)
	}
	if m.input != "hi" {
		t.Fatalf("input = %q, want %q", m.input, "hi")
	}

	// 3. Press enter (sends message). We can't easily run the cmd here
	//    since it would try to POST, but we verify the model state.
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = asModel(t, updated)
	if m.input != "" {
		t.Errorf("input should be cleared")
	}
	if !m.streaming {
		t.Error("should be streaming")
	}
	if len(m.messages) != 1 {
		t.Fatalf("messages = %d, want 1", len(m.messages))
	}
	if cmd == nil {
		t.Error("should have a send command")
	}

	// 4. Receive reply.
	updated, _ = m.Update(agentReplyMsg{role: "assistant", content: "Hello!"})
	m = asModel(t, updated)
	if m.streaming {
		t.Error("streaming should be off after reply")
	}
	if len(m.messages) != 2 {
		t.Fatalf("messages = %d, want 2", len(m.messages))
	}

	// 5. View should contain both messages.
	view := m.View()
	if !strings.Contains(view, "you: hi") {
		t.Error("view should contain user message")
	}
	if !strings.Contains(view, "assistant: Hello!") {
		t.Error("view should contain assistant reply")
	}

	// 6. Tab to chat panel and scroll.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = asModel(t, updated)
	if m.focused != PanelChat {
		t.Error("should be on chat panel")
	}
}

// ---------------------------------------------------------------------------
// Edge cases
// ---------------------------------------------------------------------------

func TestModel_View_SessionIDShort(t *testing.T) {
	// sessionID shorter than 8 chars should not panic.
	m := NewModel()
	m.width = 100
	m.height = 30
	m.status = StatusConnected
	m.sessionID = "abc" // too short for [:8]
	// View checks len(m.sessionID) >= 8, so this should not include session text.
	view := m.View()
	if strings.Contains(view, "session:") {
		t.Error("short session ID should not be displayed")
	}
}

func TestModel_View_CursorMidInput(t *testing.T) {
	m := NewModel()
	m.width = 100
	m.height = 30
	m.focused = PanelInput
	m.input = "abcdef"
	m.cursor = 3
	view := m.View()
	// Cursor replaces the character at position 3 ('d') with block char.
	if !strings.Contains(view, "\u2588") {
		t.Error("view should contain block cursor character")
	}
}
