// Code organization: test file split by responsibility (~500-line cap).
package tui

import (
	"testing"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
)

// ---------------------------------------------------------------------------
// Key handling — tab / shift+tab panel cycling
// ---------------------------------------------------------------------------

func TestHandleKey_Tab(t *testing.T) {
	m := NewModel()
	// Input -> Chat -> Logs -> Input
	steps := []FocusedPanel{PanelChat, PanelLogs, PanelInput}
	for i, expected := range steps {
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyTab})
		m = asModel(t, updated)
		if m.focused != expected {
			t.Errorf("step %d: focused = %d, want %d", i, m.focused, expected)
		}
	}
}

func TestHandleKey_ShiftTab(t *testing.T) {
	m := NewModel()
	// Input -> Logs -> Chat -> Input
	steps := []FocusedPanel{PanelLogs, PanelChat, PanelInput}
	for i, expected := range steps {
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
		m = asModel(t, updated)
		if m.focused != expected {
			t.Errorf("step %d: focused = %d, want %d", i, m.focused, expected)
		}
	}
}

// ---------------------------------------------------------------------------
// Key handling — ctrl+c quit
// ---------------------------------------------------------------------------

func TestHandleKey_CtrlC(t *testing.T) {
	m := NewModel()
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd == nil {
		t.Fatal("ctrl+c should produce a quit command")
	}
	// Execute the command and check for tea.Quit behavior.
	msg := cmd()
	if _, ok := msg.(tea.QuitMsg); !ok {
		t.Errorf("ctrl+c cmd should produce QuitMsg, got %T", msg)
	}
}

// ---------------------------------------------------------------------------
// Key handling — text input
// ---------------------------------------------------------------------------

func TestHandleKey_TypingCharacters(t *testing.T) {
	m := NewModel()
	m.focused = PanelInput

	for _, ch := range "hello" {
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{ch}})
		m = asModel(t, updated)
	}
	if m.input != "hello" {
		t.Errorf("input = %q, want %q", m.input, "hello")
	}
	if m.cursor != 5 {
		t.Errorf("cursor = %d, want 5", m.cursor)
	}
}

func TestHandleKey_TypingIgnoredInOtherPanels(t *testing.T) {
	m := NewModel()
	m.focused = PanelChat
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	model := asModel(t, updated)
	if model.input != "" {
		t.Errorf("typing in Chat panel should not modify input, got %q", model.input)
	}
}

func TestHandleKey_TypingPrintableRunes(t *testing.T) {
	m := NewModel()
	m.focused = PanelInput

	for _, ch := range "Hello," {
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{ch}})
		m = asModel(t, updated)
	}
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeySpace})
	m = asModel(t, updated)
	for _, ch := range "TUI!" {
		updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{ch}})
		m = asModel(t, updated)
	}
	if m.input != "Hello, TUI!" {
		t.Errorf("input = %q, want %q", m.input, "Hello, TUI!")
	}
	if m.cursor != len("Hello, TUI!") {
		t.Errorf("cursor = %d, want %d", m.cursor, len("Hello, TUI!"))
	}
}

// ---------------------------------------------------------------------------
// Key handling — backspace
// ---------------------------------------------------------------------------

func TestHandleKey_Backspace(t *testing.T) {
	m := NewModel()
	m.focused = PanelInput
	m.input = "hello"
	m.cursor = 5

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	model := asModel(t, updated)
	if model.input != "hell" {
		t.Errorf("input after backspace = %q, want %q", model.input, "hell")
	}
	if model.cursor != 4 {
		t.Errorf("cursor = %d, want 4", model.cursor)
	}
}

func TestHandleKey_Backspace_AtStart(t *testing.T) {
	m := NewModel()
	m.focused = PanelInput
	m.input = "hello"
	m.cursor = 0

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	model := asModel(t, updated)
	if model.input != "hello" {
		t.Errorf("input should be unchanged, got %q", model.input)
	}
	if model.cursor != 0 {
		t.Errorf("cursor should stay at 0, got %d", model.cursor)
	}
}

func TestHandleKey_Backspace_MidString(t *testing.T) {
	m := NewModel()
	m.focused = PanelInput
	m.input = "hello"
	m.cursor = 3 // between 'l' and 'l'

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	model := asModel(t, updated)
	if model.input != "helo" {
		t.Errorf("input = %q, want %q", model.input, "helo")
	}
	if model.cursor != 2 {
		t.Errorf("cursor = %d, want 2", model.cursor)
	}
}

// ---------------------------------------------------------------------------
// Key handling — left/right cursor movement
// ---------------------------------------------------------------------------

func TestHandleKey_LeftRight(t *testing.T) {
	m := NewModel()
	m.focused = PanelInput
	m.input = "abc"
	m.cursor = 3

	// Left twice.
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	m = asModel(t, updated)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	m = asModel(t, updated)
	if m.cursor != 1 {
		t.Errorf("cursor after 2 lefts = %d, want 1", m.cursor)
	}

	// Right once.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m = asModel(t, updated)
	if m.cursor != 2 {
		t.Errorf("cursor after right = %d, want 2", m.cursor)
	}
}

func TestHandleKey_Left_AtBoundary(t *testing.T) {
	m := NewModel()
	m.focused = PanelInput
	m.input = "a"
	m.cursor = 0

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	model := asModel(t, updated)
	if model.cursor != 0 {
		t.Errorf("cursor should stay at 0, got %d", model.cursor)
	}
}

func TestHandleKey_Right_AtBoundary(t *testing.T) {
	m := NewModel()
	m.focused = PanelInput
	m.input = "ab"
	m.cursor = 2

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRight})
	model := asModel(t, updated)
	if model.cursor != 2 {
		t.Errorf("cursor should stay at 2, got %d", model.cursor)
	}
}

// ---------------------------------------------------------------------------
// Key handling — up/down scrolling
// ---------------------------------------------------------------------------

func TestHandleKey_UpDown_ChatPanel(t *testing.T) {
	m := NewModel()
	m.focused = PanelChat
	m.chatScroll = 5

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = asModel(t, updated)
	if m.chatScroll != 4 {
		t.Errorf("chatScroll after up = %d, want 4", m.chatScroll)
	}

	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = asModel(t, updated)
	if m.chatScroll != 5 {
		t.Errorf("chatScroll after down = %d, want 5", m.chatScroll)
	}
}

func TestHandleKey_Up_ChatAtZero(t *testing.T) {
	m := NewModel()
	m.focused = PanelChat
	m.chatScroll = 0

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyUp})
	model := asModel(t, updated)
	if model.chatScroll != 0 {
		t.Errorf("chatScroll should stay at 0, got %d", model.chatScroll)
	}
}

func TestHandleKey_UpDown_LogPanel(t *testing.T) {
	m := NewModel()
	m.focused = PanelLogs
	m.logScroll = 3

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = asModel(t, updated)
	if m.logScroll != 2 {
		t.Errorf("logScroll after up = %d, want 2", m.logScroll)
	}

	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = asModel(t, updated)
	if m.logScroll != 3 {
		t.Errorf("logScroll after down = %d, want 3", m.logScroll)
	}
}

func TestHandleKey_Up_LogAtZero(t *testing.T) {
	m := NewModel()
	m.focused = PanelLogs
	m.logScroll = 0

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyUp})
	model := asModel(t, updated)
	if model.logScroll != 0 {
		t.Errorf("logScroll should stay at 0, got %d", model.logScroll)
	}
}

func TestHandleKey_UpDown_InputPanel_NoOp(t *testing.T) {
	m := NewModel()
	m.focused = PanelInput

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyUp})
	model := asModel(t, updated)
	// Up/down in input panel should not change scroll values.
	if model.chatScroll != 0 || model.logScroll != 0 {
		t.Error("up/down in input panel should not change scroll offsets")
	}
}

// ---------------------------------------------------------------------------
// Key handling — enter sends message
// ---------------------------------------------------------------------------

func TestHandleKey_Enter_SendsMessage(t *testing.T) {
	m := NewModel()
	m.focused = PanelInput
	m.input = "test message"
	m.cursor = 12
	m.height = 30

	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model := asModel(t, updated)
	if model.input != "" {
		t.Errorf("input should be cleared, got %q", model.input)
	}
	if model.cursor != 0 {
		t.Errorf("cursor should be 0, got %d", model.cursor)
	}
	if !model.streaming {
		t.Error("streaming should be true after sending")
	}
	if len(model.messages) != 1 {
		t.Fatalf("messages count = %d, want 1", len(model.messages))
	}
	if model.messages[0].Role != "user" {
		t.Errorf("message role = %q, want user", model.messages[0].Role)
	}
	if model.messages[0].Content != "test message" {
		t.Errorf("message content = %q", model.messages[0].Content)
	}
	if cmd == nil {
		t.Error("enter should produce a send command")
	}
}

func TestHandleKey_Enter_EmptyInput(t *testing.T) {
	m := NewModel()
	m.focused = PanelInput
	m.input = ""

	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model := asModel(t, updated)
	if len(model.messages) != 0 {
		t.Error("empty input should not send a message")
	}
	if cmd != nil {
		t.Error("empty input should not produce a command")
	}
}

func TestHandleKey_Enter_WhitespaceOnly(t *testing.T) {
	m := NewModel()
	m.focused = PanelInput
	m.input = "   "

	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model := asModel(t, updated)
	if len(model.messages) != 0 {
		t.Error("whitespace-only input should not send a message")
	}
	if cmd != nil {
		t.Error("whitespace-only input should not produce a command")
	}
}

func TestHandleKey_Enter_NotInputPanel(t *testing.T) {
	m := NewModel()
	m.focused = PanelChat
	m.input = "some text"

	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model := asModel(t, updated)
	if len(model.messages) != 0 {
		t.Error("enter in chat panel should not send a message")
	}
	if cmd != nil {
		t.Error("enter in chat panel should not produce a command")
	}
}

// ---------------------------------------------------------------------------
// Init produces commands
// ---------------------------------------------------------------------------

func TestModel_Init(t *testing.T) {
	m := NewModel()
	cmd := m.Init()
	if cmd == nil {
		t.Error("Init should return a command (batch of window title + session creation)")
	}
}

// Editing must move and delete by whole CHARACTERS. The cursor is a byte offset; stepping it by one
// byte left it inside "é" (2 bytes), so backspace deleted half a character and the input held invalid
// UTF-8 that was then sent as the message.
func TestHandleKey_EditsMultiByteText(t *testing.T) {
	m := NewModel()
	for _, r := range "aé😀" {
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = asModel(t, updated)
	}
	press := func(k tea.KeyType) {
		updated, _ := m.Update(tea.KeyMsg{Type: k})
		m = asModel(t, updated)
	}
	press(tea.KeyLeft) // before 😀
	press(tea.KeyBackspace)
	if m.input != "a😀" || !utf8.ValidString(m.View()) {
		t.Fatalf("after left+backspace input = %q, want %q", m.input, "a😀")
	}
	press(tea.KeyRight)
	press(tea.KeyBackspace)
	if m.input != "a" {
		t.Fatalf("after right+backspace input = %q, want %q", m.input, "a")
	}
}
