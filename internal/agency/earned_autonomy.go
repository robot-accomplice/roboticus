package agency

import (
	"fmt"
	"strings"

	"kopos/internal/core"
)

// ClassAnswers is how often the principal confirmed and declined decisions of one class.
type ClassAnswers struct {
	ActionClass         string
	Confirmed, Declined int
}

// Rate is the share of answers that were confirmations.
func (a ClassAnswers) Rate() float64 {
	n := a.Confirmed + a.Declined
	if n == 0 {
		return 0
	}
	return float64(a.Confirmed) / float64(n)
}

// GrantRequestReady reports whether the agent may ask to act alone in this class: enough answers,
// a high enough share of confirmations, an executor exists, no grant and no open or recently
// refused request exist. blocked holds the classes with an open or recently refused request.
func GrantRequestReady(cfg core.AgencyEarnedAutonomyConfig, a ClassAnswers, bounds []core.AgencyBound, blocked map[string]bool) bool {
	if !cfg.Enabled || !HasExecutor(a.ActionClass) || blocked[a.ActionClass] {
		return false
	}
	if a.Confirmed+a.Declined < cfg.MinDecisions || a.Rate() < cfg.MinAcceptanceRate {
		return false
	}
	for _, b := range bounds {
		if b.ScenarioID == GrantedScenarioID(a.ActionClass) {
			return false
		}
		// A never or propose_only answer for this class is the principal's standing word;
		// the agent does not ask around it.
		if strings.EqualFold(b.ActionClass, a.ActionClass) &&
			(b.Posture == BoundPostureNever || b.Posture == BoundPostureProposeOnly) {
			return false
		}
	}
	return true
}

// GrantRequestMessage is the text of one request to act alone, with the one-step answer.
func GrantRequestMessage(id string, a ClassAnswers) string {
	short := ShortIdeaID(id)
	return fmt.Sprintf("You confirmed %d of my last %d %q tasks. May I do these alone from now on? "+
		"Sensitive ones (money, credentials, deletions, private data) will still ask. "+
		"Reply /grant %s or /deny %s <reason>.", a.Confirmed, a.Confirmed+a.Declined, a.ActionClass, short, short)
}
