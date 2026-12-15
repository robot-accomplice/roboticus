package tui

import (
	"context"
	"fmt"
	"kopos/internal/textutil"
	"strings"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// FocusedPanel indicates which panel has keyboard focus.
type FocusedPanel int

const (
	PanelInput FocusedPanel = iota
	PanelChat
	PanelLogs
)

// ChatMessage is a single message in the conversation.
type ChatMessage struct {
	Role      string
	Content   string
	Timestamp time.Time
}

// ConnectionStatus tracks local runtime readiness for the TUI.
type ConnectionStatus int

const (
	StatusConnecting ConnectionStatus = iota
	StatusConnected
	StatusDisconnected
)

// Model is the bubbletea application model for the TUI.
type Model struct {
	// State.
	focused   FocusedPanel
	input     string
	cursor    int
	messages  []ChatMessage
	logs      []string
	sessionID string
	status    ConnectionStatus
	streaming bool
	width     int
	height    int

	// Scroll offsets.
	chatScroll int
	logScroll  int

	// Config.
	runner Runner
}

// Runner is the local application seam used by the TUI. The implementation is
// supplied by cmd/tuicmd so the TUI package does not own runtime construction.
type Runner interface {
	CreateSession(context.Context) (string, error)
	SendMessage(context.Context, string, string) (RunnerResponse, error)
}

// RunnerResponse is the terminal-visible result of a local pipeline turn.
type RunnerResponse struct {
	Role    string
	Content string
}

// NewModel creates a new TUI model.
func NewModel() Model {
	return NewModelWithRunner(nil)
}

// NewModelWithRunner creates a TUI model with an injected local runner.
func NewModelWithRunner(runner Runner) Model {
	return Model{
		focused: PanelInput,
		status:  StatusConnecting,
		runner:  runner,
	}
}

// Init starts the TUI with initial commands.
func (m Model) Init() tea.Cmd {
	return tea.Batch(
		tea.SetWindowTitle("kopos"),
		m.createSession(),
	)
}

// Update handles messages and key events.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		return m.handleKey(msg)

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case sessionCreatedMsg:
		m.sessionID = msg.sessionID
		m.status = StatusConnected
		m.addLog("Session created: " + shortID(msg.sessionID))
		return m, nil

	case agentReplyMsg:
		m.messages = append(m.messages, ChatMessage{
			Role:      msg.role,
			Content:   msg.content,
			Timestamp: time.Now(),
		})
		m.streaming = false
		m.chatScroll = max(0, len(m.messages)-visibleMessages(m.height))
		return m, nil

	case errorMsg:
		m.addLog("ERROR: " + msg.err.Error())
		if msg.disconnected {
			m.status = StatusDisconnected
		}
		m.streaming = false
		return m, nil
	}

	return m, nil
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit

	case "tab":
		m.focused = (m.focused + 1) % 3
		return m, nil

	case "shift+tab":
		m.focused = (m.focused + 2) % 3
		return m, nil

	case "enter":
		if m.focused == PanelInput && strings.TrimSpace(m.input) != "" {
			content := m.input
			m.input = ""
			m.cursor = 0
			m.messages = append(m.messages, ChatMessage{
				Role:      "user",
				Content:   content,
				Timestamp: time.Now(),
			})
			m.streaming = true
			m.chatScroll = max(0, len(m.messages)-visibleMessages(m.height))
			return m, m.sendMessage(content)
		}
		return m, nil

	case "backspace":
		if m.focused == PanelInput && m.cursor > 0 {
			// m.cursor is a byte offset kept on a rune boundary: step over a whole character.
			_, size := utf8.DecodeLastRuneInString(m.input[:m.cursor])
			m.input = m.input[:m.cursor-size] + m.input[m.cursor:]
			m.cursor -= size
		}
		return m, nil

	case " ", "space":
		if m.focused == PanelInput {
			m.input = m.input[:m.cursor] + " " + m.input[m.cursor:]
			m.cursor++
		}
		return m, nil

	case "left":
		if m.focused == PanelInput && m.cursor > 0 {
			_, size := utf8.DecodeLastRuneInString(m.input[:m.cursor])
			m.cursor -= size
		}
		return m, nil

	case "right":
		if m.focused == PanelInput && m.cursor < len(m.input) {
			_, size := utf8.DecodeRuneInString(m.input[m.cursor:])
			m.cursor += size
		}
		return m, nil

	case "up":
		switch m.focused {
		case PanelChat:
			if m.chatScroll > 0 {
				m.chatScroll--
			}
		case PanelLogs:
			if m.logScroll > 0 {
				m.logScroll--
			}
		}
		return m, nil

	case "down":
		switch m.focused {
		case PanelChat:
			m.chatScroll++
		case PanelLogs:
			m.logScroll++
		}
		return m, nil

	default:
		if m.focused == PanelInput && msg.Type == tea.KeyRunes && len(msg.Runes) > 0 {
			text := string(msg.Runes)
			m.input = m.input[:m.cursor] + text + m.input[m.cursor:]
			m.cursor += len(text)
		}
		return m, nil
	}
}

// View renders the TUI.
func (m Model) View() string {
	if m.width == 0 || m.height == 0 {
		return "Initializing..."
	}

	// Layout: 75% left (chat + input), 25% right (logs), status bar at bottom.
	leftWidth := m.width * 3 / 4
	rightWidth := m.width - leftWidth - 1
	chatHeight := m.height - 5 // room for input and status bar
	if chatHeight < 3 {
		chatHeight = 3
	}

	// Chat panel.
	chatStyle := lipgloss.NewStyle().
		Width(leftWidth - 2).
		Height(chatHeight).
		Border(lipgloss.RoundedBorder())
	if m.focused == PanelChat {
		chatStyle = chatStyle.BorderForeground(lipgloss.Color("5"))
	}

	var chatLines []string
	for _, msg := range m.messages {
		ts := msg.Timestamp.Format("15:04")
		role := msg.Role
		if role == "user" {
			role = "you"
		}
		chatLines = append(chatLines, fmt.Sprintf("[%s] %s: %s", ts, role, msg.Content))
	}
	if m.streaming {
		chatLines = append(chatLines, "⠿ thinking...")
	}
	chatContent := strings.Join(chatLines, "\n")
	chatPanel := chatStyle.Render(chatContent)

	// Logs panel.
	logStyle := lipgloss.NewStyle().
		Width(rightWidth - 2).
		Height(chatHeight).
		Border(lipgloss.RoundedBorder())
	if m.focused == PanelLogs {
		logStyle = logStyle.BorderForeground(lipgloss.Color("5"))
	}
	logContent := strings.Join(m.logs, "\n")
	logPanel := logStyle.Render(logContent)

	// Input panel.
	inputStyle := lipgloss.NewStyle().
		Width(m.width - 4).
		Border(lipgloss.RoundedBorder())
	if m.focused == PanelInput {
		inputStyle = inputStyle.BorderForeground(lipgloss.Color("5"))
	}
	inputContent := m.input
	if m.focused == PanelInput {
		// Show cursor.
		if m.cursor < len(inputContent) {
			_, size := utf8.DecodeRuneInString(inputContent[m.cursor:])
			inputContent = inputContent[:m.cursor] + "█" + inputContent[m.cursor+size:]
		} else {
			inputContent += "█"
		}
	}
	inputPanel := inputStyle.Render(inputContent)

	// Status bar.
	var statusText string
	switch m.status {
	case StatusConnected:
		statusText = "CONNECTED"
	case StatusDisconnected:
		statusText = "DISCONNECTED"
	default:
		statusText = "CONNECTING"
	}
	sessionText := ""
	if m.sessionID != "" && len(m.sessionID) >= 8 {
		sessionText = " | session:" + textutil.TruncateBytes(m.sessionID, 8)
	}
	statusBar := lipgloss.NewStyle().
		Width(m.width).
		Background(lipgloss.Color("0")).
		Foreground(lipgloss.Color("7")).
		Render(fmt.Sprintf(" %s%s | Tab=switch panels | Ctrl+C=quit", statusText, sessionText))

	// Compose.
	top := lipgloss.JoinHorizontal(lipgloss.Top, chatPanel, logPanel)
	return lipgloss.JoinVertical(lipgloss.Left, top, inputPanel, statusBar)
}

func (m *Model) addLog(msg string) {
	ts := time.Now().Format("15:04:05")
	m.logs = append(m.logs, fmt.Sprintf("[%s] %s", ts, msg))
}

func visibleMessages(height int) int {
	n := height - 8
	if n < 3 {
		return 3
	}
	return n
}

// --- Tea messages ---

type sessionCreatedMsg struct{ sessionID string }
type agentReplyMsg struct {
	role    string
	content string
}
type errorMsg struct {
	err          error
	disconnected bool
}

// --- Commands ---

func (m Model) createSession() tea.Cmd {
	return func() tea.Msg {
		if m.runner == nil {
			return errorMsg{err: fmt.Errorf("TUI local runtime is not configured"), disconnected: true}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		sessionID, err := m.runner.CreateSession(ctx)
		if err != nil {
			return errorMsg{err: err, disconnected: true}
		}
		if strings.TrimSpace(sessionID) == "" {
			return errorMsg{err: fmt.Errorf("TUI local runtime did not return a session id"), disconnected: true}
		}
		return sessionCreatedMsg{sessionID: sessionID}
	}
}

func (m Model) sendMessage(content string) tea.Cmd {
	return func() tea.Msg {
		if m.runner == nil {
			return errorMsg{err: fmt.Errorf("TUI local runtime is not configured"), disconnected: true}
		}
		if strings.TrimSpace(m.sessionID) == "" {
			return errorMsg{err: fmt.Errorf("session is not ready yet")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		reply, err := m.runner.SendMessage(ctx, m.sessionID, content)
		if err != nil {
			return errorMsg{err: err}
		}
		role := strings.TrimSpace(reply.Role)
		if role == "" {
			role = "assistant"
		}
		return agentReplyMsg{role: role, content: reply.Content}
	}
}

func shortID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return textutil.TruncateBytes(id, 8)
}
