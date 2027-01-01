package pipeline

import (
	"roboticus/internal/session"
)

// Session is an alias for the shared session type.
type Session = session.Session

// NewSession creates a pipeline session with the given identity.
func NewSession(id, agentID, agentName string) *Session {
	return session.New(id, agentID, agentName)
}

// LoopConfig controls the ReAct loop behavior.
// Defined here so pipeline can pass it without importing agent.
type LoopConfig struct {
	MaxTurns      int
	IdleThreshold int
	LoopWindow    int
}
