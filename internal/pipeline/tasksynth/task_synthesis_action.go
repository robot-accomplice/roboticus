// Code organization: part of package pipeline, split from task_synthesis.go (~500-line cap).
package tasksynth

// PlannedActionKind enumerates the possible planned actions from task synthesis.
// Matches Rust's PlannedAction enum.
type PlannedActionKind int

const (
	PlannedActionExecuteDirectly      PlannedActionKind = iota // Handle in current agent
	PlannedActionDelegateToSpecialist                          // Route to a specialist subagent
	PlannedActionComposeSubagent                               // Create a new subagent on the fly
)

// FormatPlannedAction converts a PlannedAction string (from SynthesizeTaskState) to
// a human-readable label. Matches Rust's format_planned_action().
func FormatPlannedAction(action string) string {
	switch action {
	case "execute_directly":
		return "Execute Directly"
	case "delegate_to_specialist":
		return "Delegate to Specialist"
	case "compose_subagent":
		return "Compose Sub-Agent"
	default:
		return "Execute Directly"
	}
}

// PlannedActionToKind parses a planned action string into a typed enum.
func PlannedActionToKind(action string) PlannedActionKind {
	switch action {
	case "delegate_to_specialist":
		return PlannedActionDelegateToSpecialist
	case "compose_subagent":
		return PlannedActionComposeSubagent
	default:
		return PlannedActionExecuteDirectly
	}
}

// RetrievalStrategy describes the memory retrieval approach for a turn.
// Matches Rust's decide_retrieval_strategy() output.
type RetrievalStrategy struct {
	Strategy string // "semantic", "recency", "hybrid", "none"
	Budget   int    // Token budget for retrieval
	Reason   string // Why this strategy was chosen
}

// RetrievalBudget is the memory a turn may retrieve (Tokens) and how the turn kind scales it. The
// pipeline fills it from memory.turn_budget_tokens and the factors after it.
type RetrievalBudget struct {
	Tokens                 int
	ComplexFactor          float64 // for a complex question
	LongConversationFactor float64 // once the session is longer than LongConversationTurns
	LongConversationTurns  int
}

func scaled(tokens int, factor float64) int { return int(float64(tokens) * factor) }

// DecideRetrievalStrategy determines the optimal memory retrieval approach
// based on task synthesis results and session context.
// Matches Rust's decide_retrieval_strategy(): a separate decision function
// that decouples retrieval policy from retrieval execution (H10 stage separation).
func DecideRetrievalStrategy(synthesis TaskSynthesis, sessionTurns int, b RetrievalBudget) RetrievalStrategy {
	defaultBudget := b.Tokens
	// No retrieval for simple conversational turns without history.
	if !synthesis.RetrievalNeeded && sessionTurns <= 1 {
		return RetrievalStrategy{Strategy: "none", Budget: 0, Reason: "simple conversational turn, no history"}
	}

	// Questions benefit from semantic retrieval (find relevant memories).
	if synthesis.Intent == "question" {
		budget := defaultBudget
		if synthesis.Complexity == "complex" {
			budget = scaled(defaultBudget, b.ComplexFactor)
		}
		return RetrievalStrategy{Strategy: "semantic", Budget: budget, Reason: "question intent benefits from semantic search"}
	}

	// Code and task intents need hybrid retrieval (recent context + semantic).
	if synthesis.Intent == "code" || synthesis.Intent == "task" {
		return RetrievalStrategy{Strategy: "hybrid", Budget: defaultBudget, Reason: "task/code intent needs recent + semantic context"}
	}

	// Long conversations need recency retrieval to maintain coherence.
	if sessionTurns > b.LongConversationTurns {
		return RetrievalStrategy{Strategy: "recency", Budget: scaled(defaultBudget, b.LongConversationFactor), Reason: "long conversation, prioritize recent context"}
	}

	// Default: semantic for anything with retrieval need.
	if synthesis.RetrievalNeeded {
		return RetrievalStrategy{Strategy: "semantic", Budget: defaultBudget, Reason: "retrieval needed based on task analysis"}
	}

	return RetrievalStrategy{Strategy: "none", Budget: 0, Reason: "no retrieval benefit detected"}
}

// matchCapabilities compares capability tokens against available skills.
// Returns (fit_ratio, unmatched_capability_tokens).
//
// The second return value is NOT a list of skills. A capability token is a word
// of four or more letters taken from the turn content. A token that matches no
// skill name is reported as it is, so the value holds words from the prompt. A
// reader who wants the skills the turn needed cannot get them from here,
// because this function never learns what the turn needed.
func matchCapabilities(capTokens, skills []string) (float64, []string) {
	if len(capTokens) == 0 {
		return 1.0, nil
	}

	skillSet := make(map[string]bool, len(skills))
	for _, s := range skills {
		for _, word := range lexiconTokens(s) {
			skillSet[word] = true
		}
	}

	matched := 0
	var missing []string
	for _, tok := range capTokens {
		if skillSet[tok] {
			matched++
		} else {
			missing = append(missing, tok)
		}
	}

	fit := float64(matched) / float64(len(capTokens))
	return fit, missing
}
