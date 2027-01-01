package agent

import "roboticus/internal/session"

// Session is an alias for the shared session type.
type Session = session.Session

// AssembledContext is the token breakdown of an assembled request (session.AssembledContext).
type AssembledContext = session.AssembledContext

// EvidenceDegradeFloor is an alias for the per-turn evidence degradation floor.
type EvidenceDegradeFloor = session.EvidenceDegradeFloor

// NewSession creates a session with the given identity.
func NewSession(id, agentID, agentName string) *Session {
	return session.New(id, agentID, agentName)
}
