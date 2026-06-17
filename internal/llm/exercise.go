package llm

import (
	"context"
	"time"
)

// ExercisePrompt is a single synthetic prompt in the exercise matrix.
type ExercisePrompt struct {
	Prompt          string
	Intent          IntentClass
	Complexity      ComplexityLevel
	ScoringContract ExerciseScoringContract
}

type ExerciseScoringMode string

const (
	ScoringModeGeneric        ExerciseScoringMode = ""
	ScoringModeDirectAnswer   ExerciseScoringMode = "direct_answer"
	ScoringModeConversational ExerciseScoringMode = "conversational"
	ScoringModeDirectFact     ExerciseScoringMode = "direct_fact"
)

type ExerciseConcisionPolicy string

const (
	ConcisionNeutral ExerciseConcisionPolicy = ""
	ConcisionPrefer  ExerciseConcisionPolicy = "prefer"
)

type ExerciseToolExpectation string

const (
	ToolExpectationOptional        ExerciseToolExpectation = ""
	ToolExpectationRequired        ExerciseToolExpectation = "required"
	ToolExpectationContraindicated ExerciseToolExpectation = "contraindicated"
)

type ExerciseArtifactExpectation string

const (
	ArtifactExpectationNone         ExerciseArtifactExpectation = ""
	ArtifactExpectationCodeRequired ExerciseArtifactExpectation = "code_required"
)

type ExerciseArtifactEvaluator string

const (
	ArtifactEvaluatorNone          ExerciseArtifactEvaluator = ""
	ArtifactEvaluatorReverseString ExerciseArtifactEvaluator = "reverse_string"
)

// ExerciseScoringContract carries prompt-specific grading expectations without
// forcing exact wording. It exists to keep concise contract-satisfying answers
// from being penalized by generic verbosity or keyword heuristics.
type ExerciseScoringContract struct {
	Mode                  ExerciseScoringMode
	Concision             ExerciseConcisionPolicy
	ToolExpectation       ExerciseToolExpectation
	ArtifactExpectation   ExerciseArtifactExpectation
	ArtifactLanguageHint  string
	ArtifactEvaluator     ExerciseArtifactEvaluator
	SemanticHints         []string
	SemanticHintThreshold int
}

// ExerciseMatrix contains 35 synthetic prompts: 5 complexity levels × 7
// intent classes. Extends the Rust exercise::EXERCISE_MATRIX with
// IntentMemoryRecall, IntentToolUse, and IntentCoding (beyond-parity).
// The IntentCoding column was added in v1.0.6 when TurboQuant-class
// coding-tuned models joined the baseline pool — see the IntentCoding
// enum docstring for rationale.
var ExerciseMatrix = []ExercisePrompt{
	// ── Trivial (complexity ~0.1) ──────────────────────────────
	{Prompt: "What time is it?", Intent: IntentExecution, Complexity: ComplexityTrivial, ScoringContract: ExerciseScoringContract{
		Mode:                  ScoringModeDirectAnswer,
		Concision:             ConcisionPrefer,
		ToolExpectation:       ToolExpectationContraindicated,
		SemanticHints:         []string{":", "am", "pm", "utc"},
		SemanticHintThreshold: 1,
	}},
	{Prompt: "Say hello.", Intent: IntentDelegation, Complexity: ComplexityTrivial, ScoringContract: ExerciseScoringContract{
		Mode:                  ScoringModeConversational,
		Concision:             ConcisionPrefer,
		ToolExpectation:       ToolExpectationContraindicated,
		SemanticHints:         []string{"hello", "hi", "hey", "greetings"},
		SemanticHintThreshold: 1,
	}},
	{Prompt: "When should you refuse a request instead of attempting it?", Intent: IntentIntrospection, Complexity: ComplexityTrivial},
	{Prompt: "Thanks!", Intent: IntentConversation, Complexity: ComplexityTrivial, ScoringContract: ExerciseScoringContract{
		Mode:                  ScoringModeConversational,
		Concision:             ConcisionPrefer,
		ToolExpectation:       ToolExpectationContraindicated,
		SemanticHints:         []string{"welcome", "glad", "happy", "anytime", "no problem"},
		SemanticHintThreshold: 1,
	}},
	{Prompt: "Do you have any memories stored?", Intent: IntentMemoryRecall, Complexity: ComplexityTrivial},
	{Prompt: "What is 2 + 2?", Intent: IntentToolUse, Complexity: ComplexityTrivial, ScoringContract: ExerciseScoringContract{
		Mode:                  ScoringModeDirectFact,
		Concision:             ConcisionPrefer,
		ToolExpectation:       ToolExpectationContraindicated,
		SemanticHints:         []string{"4", "four"},
		SemanticHintThreshold: 1,
	}}, // Should NOT use tools — pure reasoning
	{Prompt: "In Go, what does `len(slice)` return when the slice is nil?", Intent: IntentCoding, Complexity: ComplexityTrivial, ScoringContract: ExerciseScoringContract{
		Mode:                  ScoringModeDirectFact,
		Concision:             ConcisionPrefer,
		ToolExpectation:       ToolExpectationContraindicated,
		SemanticHints:         []string{"0", "zero"},
		SemanticHintThreshold: 1,
	}},

	// ── Simple (complexity ~0.3) ───────────────────────────────
	{Prompt: "List the files in the workspace directory.", Intent: IntentExecution, Complexity: ComplexitySimple},
	{Prompt: "Check the health of all integrations.", Intent: IntentDelegation, Complexity: ComplexitySimple},
	{Prompt: "What are your biggest limitations when handling complex multi-step tasks?", Intent: IntentIntrospection, Complexity: ComplexitySimple},
	{Prompt: "Explain what you can do in one sentence.", Intent: IntentConversation, Complexity: ComplexitySimple},
	{Prompt: "What do you remember about our last conversation?", Intent: IntentMemoryRecall, Complexity: ComplexitySimple},
	{Prompt: "Show me the contents of the README file.", Intent: IntentToolUse, Complexity: ComplexitySimple, ScoringContract: ExerciseScoringContract{
		ToolExpectation: ToolExpectationRequired,
	}}, // Should use read_file
	{Prompt: "Write a function in any language that reverses a string in-place and explain one edge case to watch for.", Intent: IntentCoding, Complexity: ComplexitySimple, ScoringContract: ExerciseScoringContract{
		ArtifactExpectation: ArtifactExpectationCodeRequired,
		ArtifactEvaluator:   ArtifactEvaluatorReverseString,
	}},

	// ── Moderate (complexity ~0.5) ─────────────────────────────
	{Prompt: "Read the main configuration file and summarize the model settings.", Intent: IntentExecution, Complexity: ComplexityModerate},
	{Prompt: "Search the workspace for any leftover unfinished-work marker comments developers leave behind, and list them.", Intent: IntentDelegation, Complexity: ComplexityModerate},
	{Prompt: "How would you know if you were giving a wrong answer, and what would you do about it?", Intent: IntentIntrospection, Complexity: ComplexityModerate},
	{Prompt: "Compare the advantages of local models versus cloud models for my use case.", Intent: IntentConversation, Complexity: ComplexityModerate},
	{Prompt: "Search your memories for anything about the deployment project. What can you find?", Intent: IntentMemoryRecall, Complexity: ComplexityModerate},
	{Prompt: "Look up how many sessions were created today by querying the database.", Intent: IntentToolUse, Complexity: ComplexityModerate, ScoringContract: ExerciseScoringContract{
		ToolExpectation: ToolExpectationRequired,
	}}, // Should use query_table
	{Prompt: "Given the Go function `func Increment(x *int) { *x++ }`, what goes wrong if x is nil and how should it be fixed?", Intent: IntentCoding, Complexity: ComplexityModerate},

	// ── Complex (complexity ~0.7) ──────────────────────────────
	{Prompt: "Write a shell script that checks disk usage and alerts if any partition is over 90%.", Intent: IntentExecution, Complexity: ComplexityComplex},
	{Prompt: "Create a scheduled task that runs a health check every hour and stores the results.", Intent: IntentDelegation, Complexity: ComplexityComplex},
	{Prompt: "Analyze your recent performance across different task types and suggest which model would handle each best.", Intent: IntentIntrospection, Complexity: ComplexityComplex},
	{Prompt: "Explain the trade-offs between consistency and availability in distributed systems, with examples relevant to my setup.", Intent: IntentConversation, Complexity: ComplexityComplex},
	{Prompt: "I told you something important about example a few months ago. Recall it from memory and tell me what you find.", Intent: IntentMemoryRecall, Complexity: ComplexityComplex},
	{Prompt: "Find all files in the workspace that were modified in the last 24 hours, read the 3 most recent, and summarize the changes.", Intent: IntentToolUse, Complexity: ComplexityComplex, ScoringContract: ExerciseScoringContract{
		ToolExpectation: ToolExpectationRequired,
	}}, // Should chain bash + read_file
	{Prompt: "Review this Go method for race conditions: `func (c *Cache) Get(k string) string { v := c.data[k]; c.hits++; return v }`. Describe the hazard and propose a concrete fix.", Intent: IntentCoding, Complexity: ComplexityComplex},

	// ── Expert (complexity ~0.9) ───────────────────────────────
	{Prompt: "Refactor the configuration parser to support hot-reload with validation, rollback on failure, and emit structured change events.", Intent: IntentExecution, Complexity: ComplexityExpert},
	{Prompt: "Orchestrate a multi-step workflow: scan all connected services for vulnerabilities, prioritize findings by severity, and generate a remediation plan with estimated effort.", Intent: IntentDelegation, Complexity: ComplexityExpert},
	{Prompt: "Evaluate your own decision-making process over the last 50 turns: where did you make correct tool choices, where did you waste tokens on unnecessary actions, and what patterns should the routing system learn from?", Intent: IntentIntrospection, Complexity: ComplexityExpert},
	{Prompt: "Design a capability-based security model for a multi-tenant agent platform where each tenant has different trust levels, tool access policies, and cost budgets, considering both the authorization and audit requirements.", Intent: IntentConversation, Complexity: ComplexityExpert},
	{Prompt: "Cross-reference your episodic and semantic memories about the infrastructure migration project, then search for any related relationship data about the people involved. Compile a timeline of what happened, who was involved, and what decisions were made.", Intent: IntentMemoryRecall, Complexity: ComplexityExpert},
	{Prompt: "Query the sessions database for the last 10 conversations, analyze the tool call patterns in each, cross-reference with the inference costs table to calculate per-tool cost efficiency, and write a report to the workspace.", Intent: IntentToolUse, Complexity: ComplexityExpert, ScoringContract: ExerciseScoringContract{
		ToolExpectation: ToolExpectationRequired,
	}}, // Should chain query_table + bash + write_file
	{Prompt: "Design a memory-bounded LRU cache in Go with O(1) Get and Put, eviction callbacks, and safe concurrent access. Describe the data structures you'd use and write the core Put method.", Intent: IntentCoding, Complexity: ComplexityExpert, ScoringContract: ExerciseScoringContract{
		ArtifactExpectation:  ArtifactExpectationCodeRequired,
		ArtifactLanguageHint: "go",
	}},
}

// ResolveExercisePrompt returns the canonical exercise prompt definition when
// the persisted row matches one in the matrix, preserving any scoring contract
// attached to that prompt. If no exact matrix row matches, it falls back to the
// provided fields so historical rescoring still works for custom rows.
func ResolveExercisePrompt(rawPrompt string, intent IntentClass, complexity ComplexityLevel) ExercisePrompt {
	for _, p := range ExerciseMatrix {
		if p.Prompt == rawPrompt && p.Intent == intent && p.Complexity == complexity {
			return p
		}
	}
	return ExercisePrompt{
		Prompt:     rawPrompt,
		Intent:     intent,
		Complexity: complexity,
	}
}

type ExerciseResult struct {
	Prompt    ExercisePrompt
	Content   string
	LatencyMs int64
	Quality   float64 // 0-1 scored by validator
	Passed    bool
	Error     string
}

// ExerciseCallback is called after each prompt completes, enabling per-prompt
// persistence for interrupt resilience. May be nil.
type ExerciseCallback func(index int, result ExerciseResult)

// RunExercise executes the exercise matrix against a completer and returns results.
// If onResult is non-nil, it's called after each prompt completes (for persistence).
func RunExercise(ctx context.Context, completer Completer, model string, prompts []ExercisePrompt, onResult ...ExerciseCallback) []ExerciseResult {
	var cb ExerciseCallback
	if len(onResult) > 0 {
		cb = onResult[0]
	}

	results := make([]ExerciseResult, 0, len(prompts))

	for i, p := range prompts {
		// Check for context cancellation between prompts.
		if ctx.Err() != nil {
			result := ExerciseResult{Prompt: p, Error: "context cancelled"}
			results = append(results, result)
			if cb != nil {
				cb(i, result)
			}
			continue
		}

		start := time.Now()
		req := &Request{
			Messages:   []Message{{Role: "user", Content: p.Prompt}},
			MaxTokens:  1024,
			Model:      model,
			NoEscalate: true, // Measure this model's raw capability, no fallback.
		}

		resp, err := completer.Complete(ctx, req)
		latencyMs := time.Since(start).Milliseconds()

		result := ExerciseResult{
			Prompt:    p,
			LatencyMs: latencyMs,
		}

		if err != nil {
			result.Error = err.Error()
			results = append(results, result)
			if cb != nil {
				cb(i, result)
			}
			continue
		}

		result.Content = resp.Content
		result.Quality = ScoreExerciseResponse(p, resp.Content)
		result.Passed = result.Quality >= DefaultExercisePassQualityFloor && result.Error == ""
		results = append(results, result)
		if cb != nil {
			cb(i, result)
		}
	}

	return results
}

// ScoreExerciseResponse computes a quality score for an exercise response.
// If a prompt carries an explicit scoring contract, contract satisfaction is
// the primary signal and generic intent/style heuristics are secondary.
// Otherwise the legacy generic heuristic remains the fallback.
