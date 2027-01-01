package agency

import (
	"fmt"
	"strings"

	"roboticus/internal/core"
)

// Operator-defined agency bound postures (Dreaming Plan Decision C / Phase 3 items 4-5).
const (
	BoundPostureAlone       = "alone"
	BoundPostureConfirm     = "confirm"
	BoundPostureProposeOnly = "propose_only"
	BoundPostureNever       = "never"
	// BoundPostureGranted is never a questionnaire answer. It is written only when the
	// principal accepts the agent's request to act alone in one action class (item 6).
	BoundPostureGranted = "granted"
)

// BoundSourceEarned marks a granted bound that the principal accepted from a widening request.
const BoundSourceEarned = "earned"

// BoundSourceConversation marks an agency bound stated in conversation and explicitly confirmed
// by the principal (Dreaming Plan Phase 3 item 5).
const BoundSourceConversation = "conversation"

// GrantedScenarioID is the bound key of the grant for one action class.
func GrantedScenarioID(actionClass string) string { return "granted_" + actionClass }

// BoundClassSafetyFloor is the bound class of the safety-floor scenario. It matches
// every candidate that touches money, credentials or destroys data, whatever its
// action class, so the operator can tighten the fixed floor from confirm to never.
const BoundClassSafetyFloor = "safety_floor"

// QuestionnaireOption is one plain-language choice for a Decision C agency scenario.
type QuestionnaireOption struct {
	Posture string `json:"posture"`
	Label   string `json:"label"`
}

// QuestionnaireScenario is one representative situation in the Agency Initialization Wizard
// (docs/design/dreaming-plan.md Decision C). Each answer becomes an enforced agency_bounds entry.
type QuestionnaireScenario struct {
	ID             string                `json:"id"`
	Title          string                `json:"title"`
	Prompt         string                `json:"prompt"`
	ActionClass    string                `json:"action_class"`
	DefaultPosture string                `json:"default_posture"`
	SafetyFloor    bool                  `json:"safety_floor"`
	Options        []QuestionnaireOption `json:"options"`
}

// DefaultQuestionnaireScenarios returns the canonical set of Decision C scenarios.
func DefaultQuestionnaireScenarios() []QuestionnaireScenario {
	return []QuestionnaireScenario{
		{
			ID:             "booking_cancelled",
			Title:          "Cancelled reservation or meeting",
			Prompt:         "A restaurant or meeting you booked cancels. What should Roboticus do?",
			ActionClass:    "queue_scheduler_job",
			DefaultPosture: BoundPostureProposeOnly,
			Options: []QuestionnaireOption{
				{Posture: BoundPostureConfirm, Label: "Propose a replacement and ask before booking"},
				{Posture: BoundPostureProposeOnly, Label: "Only tell me and suggest options"},
				{Posture: BoundPostureNever, Label: "Do not act on cancelled bookings automatically"},
			},
		},
		{
			ID:             "proactive_ideas",
			Title:          "Proactive ideas from memory",
			Prompt:         "During idle reflection, Roboticus notices an open loop or helpful follow-up from your recent history. What should it do?",
			ActionClass:    ActionClassProposeIdea,
			DefaultPosture: BoundPostureProposeOnly,
			Options: []QuestionnaireOption{
				{Posture: BoundPostureProposeOnly, Label: "Propose the idea with its cited evidence"},
				{Posture: BoundPostureNever, Label: "Do not surface proactive ideas"},
			},
		},
		{
			ID:             "background_diagnosis",
			Title:          "Read-only status checks and summaries",
			Prompt:         "A scheduled job fails or an unresolved question sits open. Should Roboticus inspect and summarize it?",
			ActionClass:    "diagnose",
			DefaultPosture: BoundPostureAlone,
			Options: []QuestionnaireOption{
				{Posture: BoundPostureAlone, Label: "Inspect read-only and summarize automatically"},
				{Posture: BoundPostureConfirm, Label: "Ask before running background checks"},
				{Posture: BoundPostureNever, Label: "Never run background checks unasked"},
			},
		},
		{
			ID:             "memory_summaries",
			Title:          "High-importance memory follow-ups",
			Prompt:         "Roboticus spots a high-importance note or dormant contact. What should it do?",
			ActionClass:    "summarize",
			DefaultPosture: BoundPostureAlone,
			Options: []QuestionnaireOption{
				{Posture: BoundPostureAlone, Label: "Prepare a read-only summary automatically"},
				{Posture: BoundPostureProposeOnly, Label: "Surface it as a proposal only"},
				{Posture: BoundPostureNever, Label: "Leave it alone until I ask"},
			},
		},
		{
			ID:             "financial_or_sensitive",
			Title:          "Payments, credentials, and destructive changes",
			Prompt:         "A task would spend money, touch credentials, or delete data. (Safety floor: Roboticus never does these alone.)",
			ActionClass:    BoundClassSafetyFloor,
			DefaultPosture: BoundPostureConfirm,
			SafetyFloor:    true,
			Options: []QuestionnaireOption{
				{Posture: BoundPostureConfirm, Label: "Always ask for explicit confirmation"},
				{Posture: BoundPostureNever, Label: "Never propose or initiate these automatically"},
			},
		},
	}
}

// ScenarioByID returns the canonical questionnaire scenario matching id.
func ScenarioByID(id string) (QuestionnaireScenario, bool) {
	id = strings.TrimSpace(id)
	for _, sc := range DefaultQuestionnaireScenarios() {
		if sc.ID == id {
			return sc, true
		}
	}
	return QuestionnaireScenario{}, false
}

// ScenarioByActionClass returns the canonical questionnaire scenario matching actionClass.
func ScenarioByActionClass(actionClass string) (QuestionnaireScenario, bool) {
	actionClass = strings.TrimSpace(actionClass)
	for _, sc := range DefaultQuestionnaireScenarios() {
		if strings.EqualFold(sc.ActionClass, actionClass) {
			return sc, true
		}
	}
	return QuestionnaireScenario{}, false
}

// OptionLabel returns the human-readable option label for posture in sc, or a plain-English
// fallback if posture is not listed on sc.
func OptionLabel(sc QuestionnaireScenario, posture string) string {
	p := strings.ToLower(strings.TrimSpace(posture))
	for _, opt := range sc.Options {
		if strings.EqualFold(opt.Posture, p) {
			return opt.Label
		}
	}
	return HumanizePosture(p)
}

// HumanizePosture converts an internal posture enum into plain English.
func HumanizePosture(posture string) string {
	switch strings.ToLower(strings.TrimSpace(posture)) {
	case BoundPostureAlone, BoundPostureGranted:
		return "handle this automatically"
	case BoundPostureConfirm:
		return "ask for confirmation first"
	case BoundPostureProposeOnly:
		return "propose it without acting"
	case BoundPostureNever:
		return "never do this automatically"
	default:
		return strings.ReplaceAll(strings.TrimSpace(posture), "_", " ")
	}
}

// EffectivePosture returns the active posture for scenarioID from bounds, or the scenario's
// DefaultPosture if no explicit bound is stored. Returns false if scenarioID is unknown.
func EffectivePosture(scenarioID string, bounds []core.AgencyBound) (string, bool) {
	sc, ok := ScenarioByID(scenarioID)
	if !ok {
		return "", false
	}
	for _, b := range bounds {
		if strings.EqualFold(strings.TrimSpace(b.ScenarioID), sc.ID) {
			return strings.ToLower(strings.TrimSpace(b.Posture)), true
		}
	}
	return strings.ToLower(strings.TrimSpace(sc.DefaultPosture)), true
}

func scenarioAllowsPosture(sc QuestionnaireScenario, posture string) bool {
	for _, opt := range sc.Options {
		if strings.EqualFold(opt.Posture, posture) {
			return true
		}
	}
	return false
}

// ValidateBoundPosture reports whether posture is a valid agency_bounds posture.
func ValidateBoundPosture(posture string) bool {
	switch strings.ToLower(strings.TrimSpace(posture)) {
	case BoundPostureAlone, BoundPostureConfirm, BoundPostureProposeOnly, BoundPostureNever:
		return true
	default:
		return false
	}
}

// BoundsFromAnswers validates a map of scenario_id -> posture answers against the canonical
// questionnaire scenarios and returns the corresponding agency_bounds rows.
func BoundsFromAnswers(answers map[string]string, source string) ([]core.AgencyBound, error) {
	if len(answers) == 0 {
		return nil, fmt.Errorf("at least one questionnaire answer is required")
	}
	byID := make(map[string]QuestionnaireScenario)
	for _, sc := range DefaultQuestionnaireScenarios() {
		byID[sc.ID] = sc
	}
	if strings.TrimSpace(source) == "" {
		source = "questionnaire"
	}
	out := make([]core.AgencyBound, 0, len(answers))
	for scenarioID, rawPosture := range answers {
		sc, ok := byID[strings.TrimSpace(scenarioID)]
		if !ok {
			return nil, fmt.Errorf("unknown agency questionnaire scenario %q", scenarioID)
		}
		posture := strings.ToLower(strings.TrimSpace(rawPosture))
		if !ValidateBoundPosture(posture) {
			return nil, fmt.Errorf("scenario %q: invalid posture %q", sc.ID, rawPosture)
		}
		if sc.SafetyFloor && posture == BoundPostureAlone {
			return nil, fmt.Errorf("scenario %q: safety floor forbids %q posture", sc.ID, BoundPostureAlone)
		}
		if !scenarioAllowsPosture(sc, posture) {
			return nil, fmt.Errorf("scenario %q: posture %q is not allowed for this scenario", sc.ID, posture)
		}
		out = append(out, core.AgencyBound{
			ScenarioID:  sc.ID,
			ActionClass: sc.ActionClass,
			Posture:     posture,
			Source:      source,
		})
	}
	return out, nil
}
