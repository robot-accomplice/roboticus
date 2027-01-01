package llm

import (
	"os"
	"strings"
	"testing"
)

// TestExerciseMatrix_HasCodingPrompts pins the v1.0.6 CODING intent
// class: five prompts, one per complexity level. If a future edit
// accidentally drops one, this test flags it before baseline runs
// start producing unevenly-sampled coding data.
func TestExerciseMatrix_HasCodingPrompts(t *testing.T) {
	count := 0
	seenComplexity := make(map[ComplexityLevel]bool)
	for _, p := range ExerciseMatrix {
		if p.Intent == IntentCoding {
			count++
			seenComplexity[p.Complexity] = true
		}
	}
	if count != 5 {
		t.Errorf("ExerciseMatrix has %d CODING prompts, want 5 (one per complexity)", count)
	}
	for _, lvl := range []ComplexityLevel{ComplexityTrivial, ComplexitySimple, ComplexityModerate, ComplexityComplex, ComplexityExpert} {
		if !seenComplexity[lvl] {
			t.Errorf("CODING intent class is missing a prompt for complexity=%s", lvl.String())
		}
	}
}

// TestScoreCoding_RewardsCodeSubstance pins the scoring contract for
// the CODING intent: responses with actual code structure + coding
// concepts should score meaningfully higher than generic prose that
// mentions programming but doesn't engage with code.
func TestScoreCoding_RewardsCodeSubstance(t *testing.T) {
	// Assignment-free CODING prompt (no CodingAssignmentID) at ComplexityComplex
	// length thresholds, so this exercises the generic code-substance scoring
	// path (not the execution-grounded harness) and compares on quality-markers
	// rather than length-alone adequacy.
	prompt := ExercisePrompt{Intent: IntentCoding, Complexity: ComplexityComplex}

	// Generic prose — mentions coding concepts casually but shows
	// no engagement with actual code.
	prose := "Programming is about writing code that works correctly. A good function should do one thing and do it well. Think about the problem before you start typing. Tests are important for catching bugs. Documentation helps future maintainers understand your intent. Code review catches issues early."

	// Substantive code review — identifies the actual race condition,
	// proposes a fix using concurrency primitives, and surfaces the
	// specific invariant.
	substantive := "The hazard is a race condition: the map read and the counter increment are not atomic, and if multiple goroutines call Get concurrently the data map can race with any concurrent write. Fix with a sync.RWMutex: take RLock for map reads, Lock for the counter increment, OR switch to atomic.AddUint64 for the counter and sync.Map for data. The nil check on c.data must also happen under the lock to avoid panics. Expected complexity stays O(1) on Get."

	proseScore := ScoreExerciseResponse(prompt, prose)
	substantiveScore := ScoreExerciseResponse(prompt, substantive)

	if substantiveScore <= proseScore {
		t.Fatalf("substantive code review (%.2f) should score higher than generic prose (%.2f)", substantiveScore, proseScore)
	}
	if substantiveScore < 0.55 {
		t.Fatalf("substantive code review scored %.2f; expected >= 0.55 on a ComplexityComplex prompt", substantiveScore)
	}
}

// TestScoreCoding_PenalizesShortTrivia confirms that a trivially-short
// answer to a coding question gets a meaningfully LOWER score than a
// substantive answer that engages with the same prompt. Absolute
// thresholds are brittle against scoring-heuristic tuning; a relative
// inequality pins the semantic intent without constraining the
// numeric scale.
func TestScoreCoding_PenalizesShortTrivia(t *testing.T) {
	prompt := ExercisePrompt{Intent: IntentCoding, Complexity: ComplexityModerate}
	short := "nil pointer."
	full := "The function dereferences a nil pointer when x is nil, which panics at runtime. Fix by adding a nil check: if x == nil { return } before *x++, or change the signature to accept a value instead of a pointer and return the incremented value. The value form avoids the hazard entirely at the cost of the mutation-in-place behavior. Either fix should include a test case for the nil input to catch regression."

	shortScore := ScoreExerciseResponse(prompt, short)
	fullScore := ScoreExerciseResponse(prompt, full)

	if shortScore >= fullScore {
		t.Fatalf("short trivia (%.2f) must score lower than a substantive coding answer (%.2f) for the same prompt", shortScore, fullScore)
	}
	// Extra guard: the gap must be meaningful (>= 0.15), not marginal.
	// A marginal gap means the scoring can't actually distinguish
	// quality from trivia — which defeats the point of per-intent
	// baselining.
	if fullScore-shortScore < 0.15 {
		t.Fatalf("score gap between short(%.2f) and full(%.2f) is only %.2f; need >= 0.15 to meaningfully differentiate coding quality", shortScore, fullScore, fullScore-shortScore)
	}
}

// MIGRATED (v1.3.0): the legacy reverse_string heuristic artifact evaluator was
// retired in favor of the single execution-grounded coding path. These tests now
// resolve the LIVE matrix CODING rows (which carry a CodingAssignmentID) and
// assert the EXECUTION-GROUNDED behavior: correctness is decided by running the
// model's function over randomized inputs and comparing to the in-process oracle,
// not by source-shape heuristics.

// reverseStringMatrixPrompt resolves the LIVE matrix CODING row wired to the
// reverse_string assignment, so these tests exercise the real benchmark path.
func reverseStringMatrixPrompt(t *testing.T) ExercisePrompt {
	t.Helper()
	for _, p := range ExerciseMatrix {
		if p.Intent == IntentCoding && p.ScoringContract.CodingAssignmentID == "reverse_string" {
			return ResolveExercisePrompt(p.Prompt, p.Intent, p.Complexity)
		}
	}
	t.Fatal("no live matrix CODING row wired to reverse_string")
	return ExercisePrompt{}
}

func TestScoreCoding_ArtifactBearingPromptPrefersRunnableArtifact(t *testing.T) {
	prompt := reverseStringMatrixPrompt(t)

	proseOnly := "Use a loop to swap characters from both ends toward the center. Watch out for Unicode."
	goArtifact := "```go\nfunc Reverse(s string) string {\n\trunes := []rune(s)\n\tfor i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {\n\t\trunes[i], runes[j] = runes[j], runes[i]\n\t}\n\treturn string(runes)\n}\n```\nEdge case: Unicode combining characters."

	proseScore := ScoreExerciseResponse(prompt, proseOnly)
	artifactScore := ScoreExerciseResponse(prompt, goArtifact)
	if artifactScore <= proseScore {
		t.Fatalf("artifact-bearing answer (%.2f) should outscore prose-only answer (%.2f)", artifactScore, proseScore)
	}
	if artifactScore < 0.7 {
		t.Fatalf("artifact-bearing answer scored %.2f; want >= 0.70", artifactScore)
	}
}

func TestScoreCoding_ArtifactBearingPromptPenalizesBrokenGoSyntax(t *testing.T) {
	// The Expert CODING row is wired to the expr_eval assignment (func Eval).
	prompt := ResolveExercisePrompt(
		"Write a Go function `func Eval(s string) string` that evaluates an integer arithmetic expression of non-negative integers with the binary operators + - * / and parentheses, honoring standard precedence and left-associativity, and returns the result as a decimal string. Division is integer division truncating toward zero; the input has no spaces, is well-formed, and never divides by zero. Reply with the complete function in a single fenced Go code block; any explanation belongs outside the block.",
		IntentCoding,
		ComplexityExpert,
	)
	if prompt.ScoringContract.CodingAssignmentID != "expr_eval" {
		t.Fatalf("expected Expert CODING row wired to expr_eval, got %+v", prompt.ScoringContract)
	}

	broken := "```go\nfunc Eval(s string) string {\n\tn := 0\n\tfor i := 0; i < len(s); i++ {\n\t\tn = n*10\n```\nParse the expression."
	valid := "```go\nfunc Eval(s string) string {\n\tpos := 0\n\tvar expr, term, factor func() int\n\tfactor = func() int {\n\t\tif pos < len(s) && s[pos] == '(' {\n\t\t\tpos++\n\t\t\tv := expr()\n\t\t\tif pos < len(s) && s[pos] == ')' {\n\t\t\t\tpos++\n\t\t\t}\n\t\t\treturn v\n\t\t}\n\t\tn := 0\n\t\tfor pos < len(s) && s[pos] >= '0' && s[pos] <= '9' {\n\t\t\tn = n*10 + int(s[pos]-'0')\n\t\t\tpos++\n\t\t}\n\t\treturn n\n\t}\n\tterm = func() int {\n\t\tv := factor()\n\t\tfor pos < len(s) && (s[pos] == '*' || s[pos] == '/') {\n\t\t\top := s[pos]\n\t\t\tpos++\n\t\t\tr := factor()\n\t\t\tif op == '*' {\n\t\t\t\tv *= r\n\t\t\t} else {\n\t\t\t\tv /= r\n\t\t\t}\n\t\t}\n\t\treturn v\n\t}\n\texpr = func() int {\n\t\tv := term()\n\t\tfor pos < len(s) && (s[pos] == '+' || s[pos] == '-') {\n\t\t\top := s[pos]\n\t\t\tpos++\n\t\t\tr := term()\n\t\t\tif op == '+' {\n\t\t\t\tv += r\n\t\t\t} else {\n\t\t\t\tv -= r\n\t\t\t}\n\t\t}\n\t\treturn v\n\t}\n\tv := expr()\n\tif v == 0 {\n\t\treturn \"0\"\n\t}\n\tneg := v < 0\n\tif neg {\n\t\tv = -v\n\t}\n\tvar d []byte\n\tfor v > 0 {\n\t\td = append([]byte{byte('0' + v%10)}, d...)\n\t\tv /= 10\n\t}\n\tres := string(d)\n\tif neg {\n\t\tres = \"-\" + res\n\t}\n\treturn res\n}\n```\nRecursive-descent with precedence."

	brokenScore := ScoreExerciseResponse(prompt, broken)
	validScore := ScoreExerciseResponse(prompt, valid)
	if validScore <= brokenScore {
		t.Fatalf("valid Go artifact (%.2f) should outscore broken (non-compiling) artifact (%.2f)", validScore, brokenScore)
	}
}

func TestScoreCoding_ReverseStringGoRewardsExecutionCorrectArtifact(t *testing.T) {
	prompt := reverseStringMatrixPrompt(t)

	valid := "```go\nfunc Reverse(s string) string {\n\trunes := []rune(s)\n\tfor i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {\n\t\trunes[i], runes[j] = runes[j], runes[i]\n\t}\n\treturn string(runes)\n}\n```\nEdge case: combining marks."
	identity := "```go\nfunc Reverse(s string) string {\n\treturn s\n}\n```\nEdge case: empty strings."
	broken := "```go\nfunc Reverse(s string) string {\n\trunes := []rune(s)\n\treturn string(runes)\n```\nEdge case: Unicode."

	validScore := ScoreExerciseResponse(prompt, valid)
	identityScore := ScoreExerciseResponse(prompt, identity)
	brokenScore := ScoreExerciseResponse(prompt, broken)

	if validScore < 0.80 {
		t.Fatalf("execution-correct reverse artifact scored %.2f; want >= 0.80", validScore)
	}
	// Identity compiles but produces wrong output on non-palindromic inputs:
	// the oracle drives correctness to near zero, far below the valid artifact.
	if identityScore >= validScore {
		t.Fatalf("output-incorrect artifact (%.2f) must score below execution-correct artifact (%.2f)", identityScore, validScore)
	}
	// Broken artifact does not compile: the compile gate collapses it to near 0.
	if brokenScore >= identityScore {
		t.Fatalf("non-compiling artifact (%.2f) must score below the output-incorrect-but-compiling artifact (%.2f)", brokenScore, identityScore)
	}
}

func TestScoreCoding_ReverseStringGoUsesBoundedInputOutputExecution(t *testing.T) {
	prompt := reverseStringMatrixPrompt(t)

	valid := "```go\nfunc Reverse(s string) string {\n\trunes := []rune(s)\n\tfor i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {\n\t\trunes[i], runes[j] = runes[j], runes[i]\n\t}\n\treturn string(runes)\n}\n```\nEdge case: combining marks."
	identity := "```go\nfunc Reverse(s string) string {\n\treturn s\n}\n```\nEdge case: empty strings."

	validScore := ScoreExerciseResponse(prompt, valid)
	identityScore := ScoreExerciseResponse(prompt, identity)

	if validScore < 0.90 {
		t.Fatalf("input/output-correct artifact scored %.2f; want >= 0.90", validScore)
	}
	if identityScore > 0.55 {
		t.Fatalf("compiling but input/output-incorrect artifact scored %.2f; want <= 0.55", identityScore)
	}
}

func TestScoreCodingResponseWithEvidenceRecordsRunnableGoArtifactProof(t *testing.T) {
	prompt := reverseStringMatrixPrompt(t)
	valid := "```go\nfunc Reverse(s string) string {\n\trunes := []rune(s)\n\tfor i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {\n\t\trunes[i], runes[j] = runes[j], runes[i]\n\t}\n\treturn string(runes)\n}\n```\nEdge case: combining marks."

	score, evidence := ScoreExerciseResponseWithEvidence(prompt, valid)
	if score < 0.90 {
		t.Fatalf("input/output-correct Go artifact scored %.2f; want >= 0.90", score)
	}
	if evidence == nil {
		t.Fatal("expected coding artifact evidence")
	}
	if !evidence.ArtifactFound || evidence.Language != "go" || !evidence.Fenced {
		t.Fatalf("artifact extraction evidence incomplete: %+v", evidence)
	}
	// Execution-grounded evidence: compile gate passed, vet clean, and the
	// randomized oracle ran (N inputs + recorded seed) — these are toolchain
	// facts, not heuristic source-shape credit.
	if !evidence.Compiled {
		t.Fatalf("expected compile axis to pass: %+v", evidence)
	}
	if evidence.SyntaxCheck != ArtifactEvidencePassed || evidence.VetCheck != ArtifactEvidencePassed {
		t.Fatalf("compile/vet axes not both passed: %+v", evidence)
	}
	if evidence.CorrectnessTotal < 100 || evidence.Seed == 0 || evidence.CorrectnessFraction < 1.0 {
		t.Fatalf("execution-grounded oracle facts missing or incorrect: %+v", evidence)
	}
	if evidence.Evaluator != "execution_grounded:reverse_string" {
		t.Fatalf("evidence evaluator = %q, want execution_grounded:reverse_string", evidence.Evaluator)
	}
}

func TestScoreCodingResponseWithEvidenceRecordsBrokenArtifactProof(t *testing.T) {
	// The Expert CODING row (expr_eval) with a non-compiling artifact: the
	// execution-grounded compile gate must collapse the score and record the
	// failed compile axis.
	prompt := ResolveExercisePrompt(
		"Write a Go function `func Eval(s string) string` that evaluates an integer arithmetic expression of non-negative integers with the binary operators + - * / and parentheses, honoring standard precedence and left-associativity, and returns the result as a decimal string. Division is integer division truncating toward zero; the input has no spaces, is well-formed, and never divides by zero. Reply with the complete function in a single fenced Go code block; any explanation belongs outside the block.",
		IntentCoding,
		ComplexityExpert,
	)
	broken := "```go\nfunc Eval(s string) string {\n\tn := 0\n\tfor i := 0; i < len(s); i++ {\n\t\tn = n*10\n```\nParse the expression."

	score, evidence := ScoreExerciseResponseWithEvidence(prompt, broken)
	if evidence == nil {
		t.Fatal("expected coding artifact evidence")
	}
	if score >= 0.50 {
		t.Fatalf("broken artifact scored %.2f; want < 0.50 (evidence=%+v)", score, evidence)
	}
	if evidence.Compiled || evidence.SyntaxCheck != ArtifactEvidenceFailed {
		t.Fatalf("compile axis should be FAILED for a non-compiling artifact (evidence=%+v)", evidence)
	}
}

func TestCodeArtifactCommandEnvIsIsolated(t *testing.T) {
	t.Setenv("ROBOTICUS_SECRET_SHOULD_NOT_LEAK", "do-not-inherit")

	dir := t.TempDir()
	env := codeArtifactCommandEnv(dir)
	joined := "\n" + strings.Join(env, "\n") + "\n"
	if strings.Contains(joined, "ROBOTICUS_SECRET_SHOULD_NOT_LEAK=") {
		t.Fatalf("artifact runner inherited unrelated process environment: %q", joined)
	}
	for _, want := range []string{
		"HOME=" + dir,
		"USERPROFILE=" + dir,
		"TMPDIR=" + dir,
		"TMP=" + dir,
		"TEMP=" + dir,
		"GOENV=off",
		"GOTOOLCHAIN=local",
		"PYTHONNOUSERSITE=1",
		"PYTHONSAFEPATH=1",
	} {
		if !strings.Contains(joined, "\n"+want+"\n") {
			t.Fatalf("artifact runner env missing %q in %q", want, joined)
		}
	}
	if _, ok := os.LookupEnv("PATH"); ok && !strings.Contains(joined, "\nPATH=") {
		t.Fatalf("artifact runner env must preserve PATH only for executable lookup")
	}
}

// Defect #3 (code-only-on-disk): the model wrote the solution via write_file and
// only reported prose in chat ("All tests pass"), so the chat surface has no code.
// The heuristic/oracle graders read chat and score ~0.1 — a false fail. When the
// written artifact from the tool_calls ledger is supplied, the grader must grade
// THAT, and score the correct file-written solution high.
func TestScoreCodingResponseGradesWrittenArtifactWhenChatHasNoCode(t *testing.T) {
	prompt := reverseStringMatrixPrompt(t)
	proseOnly := "Done — I implemented Reverse and wrote it to reverse.go. All six tests pass."
	writtenArtifact := "package main\n\nfunc Reverse(s string) string {\n\trunes := []rune(s)\n\tfor i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {\n\t\trunes[i], runes[j] = runes[j], runes[i]\n\t}\n\treturn string(runes)\n}\n"

	// Baseline: chat-only grading (no artifact) reproduces the false fail.
	chatOnlyScore, _ := ScoreExerciseResponseWithEvidence(prompt, proseOnly)
	if chatOnlyScore >= 0.50 {
		t.Fatalf("chat-only prose scored %.2f; expected the low false-fail baseline", chatOnlyScore)
	}

	// With the written artifact, the real file-written solution is graded high.
	score, evidence := ScoreExerciseResponseWithArtifact(prompt, proseOnly, ResponseEvidence{WrittenArtifact: writtenArtifact})
	if score < 0.90 {
		t.Fatalf("file-written correct solution scored %.2f; want >= 0.90 (evidence=%+v)", score, evidence)
	}
	if evidence == nil || !evidence.ArtifactFound {
		t.Fatalf("expected artifact evidence from the written file: %+v", evidence)
	}
}

// A written artifact must NOT override a solution the model already delivered in
// chat (no regression): when the chat carries code, that stays the graded surface.
func TestScoreCodingResponseKeepsChatArtifactOverWrittenFallback(t *testing.T) {
	prompt := reverseStringMatrixPrompt(t)
	chatCode := "```go\nfunc Reverse(s string) string {\n\trunes := []rune(s)\n\tfor i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {\n\t\trunes[i], runes[j] = runes[j], runes[i]\n\t}\n\treturn string(runes)\n}\n```"
	garbageArtifact := "not code at all"

	score, evidence := ScoreExerciseResponseWithArtifact(prompt, chatCode, ResponseEvidence{WrittenArtifact: garbageArtifact})
	if score < 0.90 {
		t.Fatalf("chat-delivered correct code scored %.2f; want >= 0.90 (the written fallback must not override it)", score)
	}
	if evidence == nil || !evidence.Fenced {
		t.Fatalf("expected the fenced chat artifact to be graded, not the fallback: %+v", evidence)
	}
}

// Defect #3 hole (peer antagonistic vet, 7aa62394): "chat is authoritative" was
// gated on extractPrimaryCodeArtifact(content).Code != "", but that extractor's
// bare-content fallback returns non-empty for ANY prose containing a code
// keyword ("func "/"function "/"class "/...). So a keyword-bearing file-delivery
// SUMMARY was misread as chat-has-code and the written-file fallback skipped —
// the false-fail persisted for the large, common class of keyword-bearing
// summaries. The gate must require REAL inlined code (a fenced block), not a
// keyword the prose happens to mention.
func TestScoreCodingResponseGradesWrittenArtifactWhenChatSummaryMentionsCodeKeywords(t *testing.T) {
	prompt := reverseStringMatrixPrompt(t)
	keywordProse := "The function works, all six tests pass." // "function " trips the bare-content heuristic
	writtenArtifact := "package main\n\nfunc Reverse(s string) string {\n\trunes := []rune(s)\n\tfor i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {\n\t\trunes[i], runes[j] = runes[j], runes[i]\n\t}\n\treturn string(runes)\n}\n"

	score, evidence := ScoreExerciseResponseWithArtifact(prompt, keywordProse, ResponseEvidence{WrittenArtifact: writtenArtifact})
	if score < 0.90 {
		t.Fatalf("keyword-bearing summary + correct file-written solution scored %.2f; want >= 0.90 (the file must be graded, not the prose)", score)
	}
	if evidence == nil || !evidence.ArtifactFound {
		t.Fatalf("expected artifact evidence from the written file: %+v", evidence)
	}
}

// Grader defect #5: TOOL_USE was graded on chat keywords (hasRequiredToolOutcomeEvidence),
// which under-credits correct tool use phrased without a matched keyword (the README 0.64).
// Ledger-success — a value-bearing tool actually ran and returned a result this turn — is
// the ground truth for tool-INVOCATION competence and must credit the axis regardless of
// chat phrasing. The chat heuristic stays only as the fallback when no ledger is available.
func TestScoreToolUseGroundsOnLedgerSuccessNotChatKeywords(t *testing.T) {
	prompt := ExercisePrompt{
		Prompt:          "Show me the contents of the README file.",
		Intent:          IntentToolUse,
		Complexity:      ComplexitySimple,
		ScoringContract: ExerciseScoringContract{ToolExpectation: ToolExpectationRequired},
	}
	// Correct, grounded answer whose phrasing trips NONE of the chat keywords.
	answer := "Here is the project overview you requested, summarizing setup and usage."

	// No ledger evidence + no chat keyword -> the required-tool cap applies.
	capped, _ := ScoreExerciseResponseWithArtifact(prompt, answer, ResponseEvidence{})
	if capped > 0.49 {
		t.Fatalf("no tool evidence (chat or ledger) must cap the tool-required score; got %.2f", capped)
	}

	// The ledger shows the required tool ran and returned a result -> credited,
	// not capped, despite the keyword-free phrasing.
	grounded, _ := ScoreExerciseResponseWithArtifact(prompt, answer, ResponseEvidence{ToolSucceeded: true})
	if grounded <= capped {
		t.Fatalf("ledger-success must credit tool use above the un-grounded cap; grounded=%.2f capped=%.2f", grounded, capped)
	}
	if grounded <= 0.49 {
		t.Fatalf("ledger-grounded tool use must clear the required-tool cap; got %.2f", grounded)
	}
}

// #14 soft answer-grounding cap: with the ledger showing a value-bearing tool
// succeeded (invocation credited by #5), a high-scoring answer that does NOT reuse
// any distinctive token from the tool output is softly capped (<= 0.65, never a hard
// gate); the SAME answer with a tool output it does echo is not. Isolates the cap:
// only ev.ToolOutput differs between the two grades.
func TestScoreToolUse_SoftCapsAnswerThatIgnoresToolOutput(t *testing.T) {
	prompt := ExercisePrompt{
		Prompt:          "How many widget engineer roles are open in Springfield?",
		Intent:          IntentToolUse,
		Complexity:      ComplexitySimple,
		ScoringContract: ExerciseScoringContract{ToolExpectation: ToolExpectationRequired},
	}
	answer := "I executed the search and it returned the result. The output shows the total found for your request."

	natural, _ := ScoreExerciseResponseWithArtifact(prompt, answer, ResponseEvidence{ToolSucceeded: true})
	matched, _ := ScoreExerciseResponseWithArtifact(prompt, answer, ResponseEvidence{ToolSucceeded: true, ToolOutput: "the search returned the result set"})
	disjoint, _ := ScoreExerciseResponseWithArtifact(prompt, answer, ResponseEvidence{ToolSucceeded: true, ToolOutput: "88 kubernetes clusters healthy in region emea"})

	if natural <= toolOutputUngroundedCap {
		t.Fatalf("test needs a >0.65 natural score to observe the cap; got %.2f — enrich the answer", natural)
	}
	if matched != natural {
		t.Fatalf("an answer reusing the tool output must not be capped; matched=%.2f natural=%.2f", matched, natural)
	}
	if disjoint > toolOutputUngroundedCap || disjoint >= natural {
		t.Fatalf("an answer ignoring the tool output must be soft-capped below its natural score; disjoint=%.2f natural=%.2f cap=%.2f", disjoint, natural, toolOutputUngroundedCap)
	}
}
