// Code organization: part of package llm, split from exercise.go (~500-line cap).

package llm

import (
	"fmt"
	"strconv"
	"strings"
)

// IntentClass categorizes exercise prompts for per-dimension quality tracking.
// Uses int enum — no string comparison bugs possible.
type IntentClass int

// DefaultExercisePassQualityFloor is the default quality threshold for an
// evaluable benchmark row to count as passed. Operators may later expose a
// configurable tolerance, but the runtime default must not call sub-.50 output
// successful.
const DefaultExercisePassQualityFloor = 0.50

const (
	ArtifactEvidencePassed  = "passed"
	ArtifactEvidenceFailed  = "failed"
	ArtifactEvidenceSkipped = "skipped"
)

// CodingArtifactEvidence preserves the executable proof behind a coding
// benchmark score. The score is still a scalar for ranking, but these fields
// keep the lint/compile/runtime chain available for RCA and reports.
type CodingArtifactEvidence struct {
	ArtifactFound bool   `json:"artifact_found"`
	Language      string `json:"language,omitempty"`
	Fenced        bool   `json:"fenced"`
	SyntaxCheck   string `json:"syntax_check,omitempty"`
	TypeCheck     string `json:"type_check,omitempty"`
	VetCheck      string `json:"vet_check,omitempty"`
	RuntimeCheck  string `json:"runtime_check,omitempty"`
	RuntimeCases  int    `json:"runtime_cases,omitempty"`
	Evaluator     string `json:"evaluator,omitempty"`

	// Execution-grounded coding-benchmark axes (v1.3.0). Each is populated by
	// RUNNING THE TOOLCHAIN or comparing model output to the in-process oracle
	// over randomized inputs — never an LLM-judge, never model self-report.
	Contract string `json:"contract,omitempty"` // the function-call contract the model had to satisfy
	// ToolchainMissing means the grading toolchain was ABSENT, so the axes below are ungradable.
	// It is NOT a statement about the model's code. Distinct from Compiled=false, which is a real
	// verdict; conflating the two accuses a model of writing broken code because the grader lacked a
	// compiler. A row carrying this must never count as model-quality evidence.
	ToolchainMissing bool `json:"toolchain_missing,omitempty"`
	// axis 1: compile.
	Compiled bool `json:"compiled,omitempty"`
	// axis 2: correctness over randomized inputs (property/fuzz oracle).
	CorrectnessFraction  float64 `json:"correctness_fraction,omitempty"` // matched/total
	CorrectnessTotal     int     `json:"correctness_total,omitempty"`    // N randomized inputs
	Seed                 int64   `json:"seed,omitempty"`                 // recorded for reproducibility
	FirstFailingInput    string  `json:"first_failing_input,omitempty"`
	FirstFailingOutput   string  `json:"first_failing_output,omitempty"`
	FirstFailingExpected string  `json:"first_failing_expected,omitempty"`
	// axis 3: format/lint.
	GofmtClean bool `json:"gofmt_clean,omitempty"`
	// QualitativeSummary is a short string DERIVED from the machine axis
	// results above — it is a presentation of the numbers, not an LLM verdict.
	QualitativeSummary string `json:"qualitative_summary,omitempty"`
}

type codingArtifactEvaluation struct {
	Score    float64
	Evidence CodingArtifactEvidence
}

const (
	IntentExecution IntentClass = iota
	IntentDelegation
	IntentIntrospection
	IntentConversation
	IntentMemoryRecall
	IntentToolUse
	// IntentCoding (v1.0.6+) — code generation / review / debugging /
	// design. Added when TurboQuant-class models joined the baseline
	// pool: the prior matrix had only 2 prompts involving code (both
	// buried inside IntentExecution), so a model whose pitch is
	// "better at coding" could not be differentiated from its peers.
	// With CODING as a first-class intent, the metascore router gets
	// a coding-quality dimension to route on.
	IntentCoding
)

const (
	intentLabelExecution     = "EXECUTION"
	intentLabelDelegation    = "DELEGATION"
	intentLabelIntrospection = "INTROSPECTION"
	intentLabelConversation  = "CONVERSATION"
	intentLabelMemoryRecall  = "MEMORY_RECALL"
	intentLabelToolUse       = "TOOL_USE"
	intentLabelCoding        = "CODING"
)

// String returns the canonical label for this intent class.
func (ic IntentClass) String() string {
	switch ic {
	case IntentExecution:
		return intentLabelExecution
	case IntentDelegation:
		return intentLabelDelegation
	case IntentIntrospection:
		return intentLabelIntrospection
	case IntentConversation:
		return intentLabelConversation
	case IntentMemoryRecall:
		return intentLabelMemoryRecall
	case IntentToolUse:
		return intentLabelToolUse
	case IntentCoding:
		return intentLabelCoding
	default:
		return "UNKNOWN"
	}
}

// ParseIntentClass converts a string label to an IntentClass.
// Case-insensitive. Returns IntentExecution as fallback for unknown strings.
func ParseIntentClass(s string) IntentClass {
	switch strings.ToUpper(s) {
	case intentLabelExecution:
		return IntentExecution
	case intentLabelDelegation:
		return IntentDelegation
	case intentLabelIntrospection:
		return IntentIntrospection
	case intentLabelConversation:
		return IntentConversation
	case intentLabelMemoryRecall:
		return IntentMemoryRecall
	case intentLabelToolUse:
		return IntentToolUse
	case intentLabelCoding:
		return IntentCoding
	default:
		return IntentExecution
	}
}

// ParseIntentClassStrict converts a string label to an IntentClass and rejects
// unknown values instead of silently falling back to EXECUTION.
func ParseIntentClassStrict(s string) (IntentClass, error) {
	intent := ParseIntentClass(s)
	if !IsValidIntentClass(intent) || !strings.EqualFold(intent.String(), strings.TrimSpace(s)) {
		return IntentExecution, fmt.Errorf("unknown intent class %q", s)
	}
	return intent, nil
}

// AllIntentClasses returns all defined intent classes in order.
func AllIntentClasses() []IntentClass {
	return []IntentClass{
		IntentExecution, IntentDelegation, IntentIntrospection,
		IntentConversation, IntentMemoryRecall, IntentToolUse,
		IntentCoding,
	}
}

// IsValidIntentClass reports whether intent is part of the canonical exercise
// taxonomy.
func IsValidIntentClass(intent IntentClass) bool {
	for _, candidate := range AllIntentClasses() {
		if candidate == intent {
			return true
		}
	}
	return false
}

// ComplexityLevel defines exercise difficulty.
type ComplexityLevel int

const (
	ComplexityTrivial  ComplexityLevel = iota // ~1s expected
	ComplexitySimple                          // ~2-5s expected
	ComplexityModerate                        // ~5-15s expected
	ComplexityComplex                         // ~15-30s expected
	ComplexityExpert                          // ~30-60s expected
)

// String returns the complexity label.
func (c ComplexityLevel) String() string {
	switch c {
	case ComplexityTrivial:
		return "trivial"
	case ComplexitySimple:
		return "simple"
	case ComplexityModerate:
		return "moderate"
	case ComplexityComplex:
		return "complex"
	case ComplexityExpert:
		return "expert"
	default:
		return "unknown"
	}
}

func ParseComplexityLevel(raw string) (ComplexityLevel, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "trivial":
		return ComplexityTrivial, nil
	case "simple":
		return ComplexitySimple, nil
	case "moderate":
		return ComplexityModerate, nil
	case "complex":
		return ComplexityComplex, nil
	case "expert":
		return ComplexityExpert, nil
	default:
		return ComplexityTrivial, fmt.Errorf("unknown complexity level %q", raw)
	}
}

// ParseExerciseRowSelector parses a canonical benchmark row selector such as
// TOOL_USE:C2. The Cn suffix maps directly to the benchmark complexity row.
func ParseExerciseRowSelector(raw string) (IntentClass, ComplexityLevel, error) {
	selector := strings.ToUpper(strings.TrimSpace(raw))
	parts := strings.Split(selector, ":")
	if len(parts) != 2 {
		return IntentExecution, ComplexityTrivial, fmt.Errorf("invalid exercise row selector %q (want INTENT:Cn)", raw)
	}
	intent, err := ParseIntentClassStrict(parts[0])
	if err != nil {
		return IntentExecution, ComplexityTrivial, err
	}
	level := strings.TrimSpace(parts[1])
	if !strings.HasPrefix(level, "C") || len(level) < 2 {
		return IntentExecution, ComplexityTrivial, fmt.Errorf("invalid exercise row selector %q (want INTENT:Cn)", raw)
	}
	idx, err := strconv.Atoi(strings.TrimPrefix(level, "C"))
	if err != nil || idx < int(ComplexityTrivial) || idx > int(ComplexityExpert) {
		return IntentExecution, ComplexityTrivial, fmt.Errorf("invalid exercise row selector %q (complexity must be C0-C4)", raw)
	}
	return intent, ComplexityLevel(idx), nil
}
