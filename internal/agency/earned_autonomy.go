package agency

import (
	"fmt"
	"strings"

	"roboticus/internal/core"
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

// GrantRequestMessage is the plain-English deterministic fallback for a request to act alone,
// using human-readable labels with zero raw enum names, hex IDs, or slash commands.
func GrantRequestMessage(_ string, a ClassAnswers) string {
	label := strings.ReplaceAll(strings.TrimSpace(a.ActionClass), "_", " ")
	if sc, ok := ScenarioByActionClass(a.ActionClass); ok {
		label = strings.ToLower(sc.Title)
	}
	return fmt.Sprintf("You confirmed %d of my last %d %s tasks. May I handle those on my own going forward? "+
		"Anything sensitive (money, credentials, deletions, or private data) will still ask first. "+
		"Just reply in plain English to let me know.", a.Confirmed, a.Confirmed+a.Declined, label)
}
