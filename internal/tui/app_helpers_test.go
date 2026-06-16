// Code organization: test file split by responsibility (~500-line cap).
package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

type fakeTUIRunner struct {
	sessionID     string
	reply         RunnerResponse
	err           error
	createCalls   int
	lastSessionID string
	lastContent   string
}

func (f *fakeTUIRunner) CreateSession(context.Context) (string, error) {
	f.createCalls++
	if f.err != nil {
		return "", f.err
	}
	if strings.TrimSpace(f.sessionID) == "" {
		return "session-1", nil
	}
	return f.sessionID, nil
}

func (f *fakeTUIRunner) SendMessage(_ context.Context, sessionID, content string) (RunnerResponse, error) {
	f.lastSessionID = sessionID
	f.lastContent = content
	if f.err != nil {
		return RunnerResponse{}, f.err
	}
	return f.reply, nil
}

// asModel extracts the Model from a tea.Model, handling both value and pointer receivers.
func asModel(t *testing.T, tm tea.Model) Model {
	t.Helper()
	switch v := tm.(type) {
	case Model:
		return v
	case *Model:
		return *v
	default:
		t.Fatalf("unexpected tea.Model type: %T", tm)
		return Model{}
	}
}
