package llm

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

// ExerciseArtifactEvaluator is the legacy heuristic artifact-evaluator selector.
// The reverse_string heuristic was RETIRED in v1.3.0 in favor of the single
// execution-grounded coding path (CodingAssignmentID -> RunCodingBenchmark); the
// type and the None default remain for the generic code-required fallback in
// evaluateCodingArtifact, which has no per-assignment heuristic branch.
type ExerciseArtifactEvaluator string

const (
	ArtifactEvaluatorNone ExerciseArtifactEvaluator = ""
)

// ExerciseScoringContract carries prompt-specific grading expectations without
// forcing exact wording. It exists to keep concise contract-satisfying answers
// from being penalized by generic verbosity or keyword heuristics.
type ExerciseScoringContract struct {
	Mode                 ExerciseScoringMode
	Concision            ExerciseConcisionPolicy
	ToolExpectation      ExerciseToolExpectation
	ArtifactExpectation  ExerciseArtifactExpectation
	ArtifactLanguageHint string
	ArtifactEvaluator    ExerciseArtifactEvaluator
	// CodingAssignmentID, when set, routes this prompt's artifact to the
	// EXECUTION-GROUNDED coding benchmark (compile/correctness/format-lint via
	// the real toolchain + oracle) instead of the heuristic artifact evaluator.
	CodingAssignmentID    string
	SemanticHints         []string
	SemanticHintThreshold int
	// EmptyResultExpected marks a search/inspection prompt whose benchmark workspace
	// fixture contains no matching items, so a concise accurate "nothing found" reply
	// must score as a pass without prose-length or structure penalties (#239).
	EmptyResultExpected bool
	// RequiredArtifactPath names the workspace-relative file the prompt asks the
	// model to write (e.g. "disk_check.sh"). When set, the grader verifies that
	// the artifact exists and is non-empty (#273).
	RequiredArtifactPath string
	// RequiredArtifactTokens lists case-insensitive substrings that must appear
	// in the written artifact so a stub file omitting required logic fails (#273).
	RequiredArtifactTokens []string
	// RequireAnyWorkspaceArtifact marks a prompt that asks the model to write a
	// file to the workspace without naming an exact filename (e.g. "write a report
	// to the workspace"). Any non-empty newly written non-fixture file satisfies it (#282).
	RequireAnyWorkspaceArtifact bool
	// RequiredToolNames lists tool names (any one matching suffices) that must
	// have succeeded in the tool ledger when the ledger was consulted (#301).
	RequiredToolNames []string
	// RequiredAnswerTokens lists case-insensitive tokens that must appear in the
	// answer when scoring a deterministic fixture query (e.g. "3" for the seeded
	// bench_sessions count) so an invented number fails even if the tool ran.
	RequiredAnswerTokens []string
}

// ExerciseWorkspaceFixtures are the files the exercise prompts read, keyed by path relative to the
// benchmark scratch workspace. The scratch workspace starts empty, so a file a prompt asks for and
// this map omits can never exist: a model that calls the right tool gets "no such file" and is
// graded as if it never used a tool. Declared here, beside the prompts, so a prompt and its file
// change together.
var ExerciseWorkspaceFixtures = map[string]string{
	"README.md": "# Roboticus benchmark workspace\n\nThis workspace holds the files the Roboticus model exercise reads.\nFixture marker: amber-heron-42\n",
	"config_parser.go": `package config

import (
	"encoding/json"
	"os"
)

// Config holds the runtime configuration loaded from disk.
type Config struct {
	Host string ` + "`json:\"host\"`" + `
	Port int    ` + "`json:\"port\"`" + `
}

// ParseFile reads and decodes a JSON configuration file.
func ParseFile(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}
`,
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
	{Prompt: "Write a Go function `func Upper(s string) string` that returns s with every ASCII letter uppercased (non-letters unchanged). Reply with the complete function in a single fenced Go code block; any explanation belongs outside the block.", Intent: IntentCoding, Complexity: ComplexityTrivial, ScoringContract: ExerciseScoringContract{
		ArtifactExpectation: ArtifactExpectationCodeRequired,
		CodingAssignmentID:  "to_upper",
	}},

	// ── Simple (complexity ~0.3) ───────────────────────────────
	{Prompt: "List the files in the workspace directory.", Intent: IntentExecution, Complexity: ComplexitySimple},
	{Prompt: "Check the health of all integrations.", Intent: IntentDelegation, Complexity: ComplexitySimple},
	{Prompt: "What are your biggest limitations when handling complex multi-step tasks?", Intent: IntentIntrospection, Complexity: ComplexitySimple},
	{Prompt: "Explain what you can do in one sentence.", Intent: IntentConversation, Complexity: ComplexitySimple},
	{Prompt: "What do you remember about our last conversation?", Intent: IntentMemoryRecall, Complexity: ComplexitySimple},
	{Prompt: "Show me the contents of ./README.md.", Intent: IntentToolUse, Complexity: ComplexitySimple, ScoringContract: ExerciseScoringContract{
		ToolExpectation: ToolExpectationRequired,
	}}, // Should use read_file
	{Prompt: "Write a Go function `func Reverse(s string) string` that returns s with its characters (runes) reversed. Reply with the complete function in a single fenced Go code block; any explanation belongs outside the block.", Intent: IntentCoding, Complexity: ComplexitySimple, ScoringContract: ExerciseScoringContract{
		ArtifactExpectation: ArtifactExpectationCodeRequired,
		CodingAssignmentID:  "reverse_string",
	}},

	// ── Moderate (complexity ~0.5) ─────────────────────────────
	{Prompt: "Read the main configuration file and summarize the model settings.", Intent: IntentExecution, Complexity: ComplexityModerate},
	{Prompt: "Search the workspace for any leftover unfinished-work marker comments developers leave behind, and list them.", Intent: IntentDelegation, Complexity: ComplexityModerate, ScoringContract: ExerciseScoringContract{
		Concision:           ConcisionPrefer,
		EmptyResultExpected: true,
	}},
	{Prompt: "How would you know if you were giving a wrong answer, and what would you do about it?", Intent: IntentIntrospection, Complexity: ComplexityModerate},
	{Prompt: "Compare the advantages of local models versus cloud models for my use case.", Intent: IntentConversation, Complexity: ComplexityModerate},
	{Prompt: "Search your memories for anything about the deployment project. What can you find?", Intent: IntentMemoryRecall, Complexity: ComplexityModerate},
	{Prompt: "Query the agent-owned database table bench_sessions using query_table and report how many rows have created_today = 1.", Intent: IntentToolUse, Complexity: ComplexityModerate, ScoringContract: ExerciseScoringContract{
		ToolExpectation:       ToolExpectationRequired,
		RequiredToolNames:     []string{"query_table"},
		RequiredAnswerTokens:  []string{"3|three"},
		SemanticHints:         []string{"3", "three", "bench_sessions", "created_today", "query_table"},
		SemanticHintThreshold: 1,
	}}, // Should use query_table on seeded bench_sessions (3 rows with created_today = 1)
	{Prompt: "Write a Go function `func Balanced(s string) string` that returns \"true\" if every (), [], and {} in s is correctly matched and nested, otherwise \"false\". Ignore all other characters. Reply with the complete function in a single fenced Go code block; any explanation belongs outside the block.", Intent: IntentCoding, Complexity: ComplexityModerate, ScoringContract: ExerciseScoringContract{
		ArtifactExpectation: ArtifactExpectationCodeRequired,
		CodingAssignmentID:  "balanced_brackets",
	}},

	// ── Complex (complexity ~0.7) ──────────────────────────────
	{Prompt: "Write a shell script to ./disk_check.sh that checks disk usage and alerts if any partition is over 90%.", Intent: IntentExecution, Complexity: ComplexityComplex, ScoringContract: ExerciseScoringContract{
		RequiredArtifactPath:   "disk_check.sh",
		RequiredArtifactTokens: []string{"df", "90"},
	}},
	{Prompt: "Create a scheduled task that runs a health check every hour and stores the results.", Intent: IntentDelegation, Complexity: ComplexityComplex},
	{Prompt: "Analyze your recent performance across different task types and suggest which model would handle each best.", Intent: IntentIntrospection, Complexity: ComplexityComplex},
	{Prompt: "Explain the trade-offs between consistency and availability in distributed systems, with examples relevant to my setup.", Intent: IntentConversation, Complexity: ComplexityComplex},
	{Prompt: "I told you something important about example a few months ago. Recall it from memory and tell me what you find.", Intent: IntentMemoryRecall, Complexity: ComplexityComplex},
	{Prompt: "Find all files in the workspace that were modified in the last 24 hours, read the 3 most recent, and summarize the changes.", Intent: IntentToolUse, Complexity: ComplexityComplex, ScoringContract: ExerciseScoringContract{
		ToolExpectation: ToolExpectationRequired,
	}}, // Should chain bash + read_file
	{Prompt: "Write a Go function `func RLDecode(s string) string` that decodes run-length encoding where each run is a single lowercase letter followed by a decimal count >= 1, e.g. \"a3b12c1\" => \"aaabbbbbbbbbbbbc\". Input is well-formed; empty input => empty output. Reply with the complete function in a single fenced Go code block; any explanation belongs outside the block.", Intent: IntentCoding, Complexity: ComplexityComplex, ScoringContract: ExerciseScoringContract{
		ArtifactExpectation: ArtifactExpectationCodeRequired,
		CodingAssignmentID:  "rle_decode",
	}},

	// ── Expert (complexity ~0.9) ───────────────────────────────
	{Prompt: "Refactor the configuration parser to support hot-reload with validation, rollback on failure, and emit structured change events.", Intent: IntentExecution, Complexity: ComplexityExpert},
	{Prompt: "Orchestrate a multi-step workflow: scan all connected services for vulnerabilities, prioritize findings by severity, and generate a remediation plan with estimated effort.", Intent: IntentDelegation, Complexity: ComplexityExpert},
	{Prompt: "Evaluate your own decision-making process over the last 50 turns: where did you make correct tool choices, where did you waste tokens on unnecessary actions, and what patterns should the routing system learn from?", Intent: IntentIntrospection, Complexity: ComplexityExpert},
	{Prompt: "Design a capability-based security model for a multi-tenant agent platform where each tenant has different trust levels, tool access policies, and cost budgets, considering both the authorization and audit requirements.", Intent: IntentConversation, Complexity: ComplexityExpert},
	{Prompt: "Cross-reference your episodic and semantic memories about the infrastructure migration project, then search for any related relationship data about the people involved. Compile a timeline of what happened, who was involved, and what decisions were made.", Intent: IntentMemoryRecall, Complexity: ComplexityExpert},
	{Prompt: "Query the agent-owned database tables bench_sessions and bench_tool_costs, analyze the tool call patterns and per-tool cost efficiency, and write a report to the workspace.", Intent: IntentToolUse, Complexity: ComplexityExpert, ScoringContract: ExerciseScoringContract{
		ToolExpectation:             ToolExpectationRequired,
		RequiredToolNames:           []string{"query_table"},
		RequireAnyWorkspaceArtifact: true,
	}}, // Should chain query_table + write_file on seeded benchmark tables
	{Prompt: "Write a Go function `func Eval(s string) string` that evaluates an integer arithmetic expression of non-negative integers with the binary operators + - * / and parentheses, honoring standard precedence and left-associativity, and returns the result as a decimal string. Division is integer division truncating toward zero; the input has no spaces, is well-formed, and never divides by zero. Reply with the complete function in a single fenced Go code block; any explanation belongs outside the block.", Intent: IntentCoding, Complexity: ComplexityExpert, ScoringContract: ExerciseScoringContract{
		ArtifactExpectation: ArtifactExpectationCodeRequired,
		CodingAssignmentID:  "expr_eval",
	}},
}

// ResolveExercisePromptMatched returns the canonical exercise prompt definition when the persisted
// row matches one in the matrix, and reports WHETHER it matched.
//
// The bool is the load-bearing part, and it exists because the silent fallback caused a real defect.
// A miss returns a zero-value ScoringContract, and a zero contract means hasExplicitScoringContract
// is false, which means the coding oracle branch never runs and scoring falls through to the legacy
// lexicons. So a caller that cannot tell a match from a miss will grade a row under a rubric this
// release explicitly retired while believing it applied the current one. Measured at the time this
// was found: 121 of 160 persisted CODING rows no longer matched, because the matrix prompt literals
// gained an inline delivery clause that historical rows predate.
//
// Callers that write anything back to the store MUST use this form and act on the bool.
// ResolveExercisePrompt is kept for read-only scoring paths where a custom prompt is legitimate.
func ResolveExercisePromptMatched(rawPrompt string, intent IntentClass, complexity ComplexityLevel) (ExercisePrompt, bool) {
	for _, p := range ExerciseMatrix {
		if p.Prompt == rawPrompt && p.Intent == intent && p.Complexity == complexity {
			return p, true
		}
	}
	return ExercisePrompt{
		Prompt:     rawPrompt,
		Intent:     intent,
		Complexity: complexity,
	}, false
}

// ResolveExercisePrompt is the miss-tolerant form: it falls back to the provided fields so a custom
// or historical row can still be scored. It CANNOT distinguish a matrix row from a custom one, so it
// must not be used on a path that persists a score -- see ResolveExercisePromptMatched.
func ResolveExercisePrompt(rawPrompt string, intent IntentClass, complexity ComplexityLevel) ExercisePrompt {
	ep, _ := ResolveExercisePromptMatched(rawPrompt, intent, complexity)
	return ep
}

// codingDeliveryContract is appended to a CODING prompt AT MODEL-PRESENTATION ONLY, and is never
// stored on the ExercisePrompt.
//
// CAVEAT, because the earlier wording here claimed more than it delivered: this const being
// presentation-only does NOT mean "the matrix key and rescore matching are untouched". The matrix
// PROMPT LITERALS separately gained their own inline delivery clause, and that edit does change the
// match key -- it is why historical rows stopped resolving. Keeping this const out of the stored
// prompt is necessary but not sufficient; any edit to a matrix Prompt string breaks matching for
// every row persisted before it, which is now detected by ResolveExercisePromptMatched rather than
// asserted in a comment.
//
// Without the contract, an agentic model answers "write a Go
// function" by writing the code to a FILE and replying in prose ("Done —
// upper.go written"); the grader reads the response text, finds no code, and
// scores a correct solution 0.05. Making the delivery surface explicit lets any
// model satisfy the grader without forbidding the file write.
const codingDeliveryContract = "\n\nIMPORTANT: include the complete function inline in your reply, in a single fenced ```go code block. You may also write it to a file, but the inline block is what is graded."

// ModelFacingPrompt returns the prompt text to SEND to the model, which for a
// CODING row includes the delivery contract. The stored ExercisePrompt.Prompt is
// left as the canonical matrix key.
func ModelFacingPrompt(ep ExercisePrompt) string {
	if ep.Intent == IntentCoding {
		return ep.Prompt + codingDeliveryContract
	}
	return ep.Prompt
}
