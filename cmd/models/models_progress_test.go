package models

// Code organization: test file split by responsibility (~500-line cap).

import (
	"bytes"
	"errors"
	"fmt"
	"roboticus/internal/llm"
	"roboticus/internal/modelbench"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
)

func TestWrapExerciseField(t *testing.T) {
	lines := wrapExerciseField("alpha beta gamma delta", 12)
	want := []string{"alpha beta", "gamma delta"}
	if fmt.Sprint(lines) != fmt.Sprint(want) {
		t.Fatalf("wrapped lines = %#v, want %#v", lines, want)
	}
}

// TestRenderPromptProgressEmitsSelfContainedRow proves each result row is a
// COMPLETE, self-labeled line — index, model tag, intent selector, status, and
// response all emitted by the render callback itself. This is the concurrency
// contract: with a local lane and N cloud lanes writing to one stdout, a row may
// NOT depend on a separately-printed prefix (that is what cross-wired a coding
// lane's response onto a TOOL_USE row). If this regresses, the live exercise
// stream scrambles again.
func TestRenderPromptProgressEmitsSelfContainedRow(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	out := captureStdout(t, func() {
		renderPromptProgress(llm.PromptOutcome{
			PromptIndex:    20,
			TotalPrompts:   35,
			Model:          "openrouter/openai/gpt-4o-mini",
			Prompt:         llm.ExercisePrompt{Intent: llm.IntentToolUse, Complexity: llm.ComplexityModerate},
			Content:        "No sessions were created today.",
			GradingReasons: []string{"hints 66% (+0.20)"},
			Quality:        0.66,
			Passed:         true,
			LatencyMs:      3600,
			ModelLatencyMs: 3600,
		})
	})

	for _, want := range []string{"[20/35]", "gpt-4o-mini", "TOOL_USE:C2", "PASS", "hints"} {
		if !strings.Contains(out, want) {
			t.Fatalf("self-contained row missing rationale %q (label must be emitted by the renderer, not a pre-printed prefix):\n%s", want, out)
		}
	}
	// The label and response must land on the SAME physical line (one atomic
	// write), so a concurrent lane cannot interleave between them.
	first := strings.SplitN(out, "\n", 2)[0]
	for _, want := range []string{"[20/35]", "gpt-4o-mini", "TOOL_USE:C2", "PASS"} {
		if !strings.Contains(first, want) {
			t.Fatalf("row label/result split across lines — %q not on the row's first line:\n%s", want, out)
		}
	}
}

// TestFormatExerciseRowLabelAlignsSelectorsAndModel pins column alignment for
// the row label: the model tag is fixed-width so the INTENT:Cx selector lands in
// the same column regardless of model name length, and equal prompt totals keep
// the selector aligned regardless of index digits. Alignment is what makes the
// concurrent (multi-model) stream scannable.
func TestFormatExerciseRowLabelAlignsSelectorsAndModel(t *testing.T) {
	execution := formatExerciseRowLabel(llm.PromptOutcome{
		PromptIndex: 1, TotalPrompts: 35, Model: "ollama/qwen2.5:7b",
		Prompt: llm.ExercisePrompt{Intent: llm.IntentExecution, Complexity: llm.ComplexityTrivial},
	})
	memory := formatExerciseRowLabel(llm.PromptOutcome{
		PromptIndex: 5, TotalPrompts: 35, Model: "openrouter/openai/gpt-4o-mini",
		Prompt: llm.ExercisePrompt{Intent: llm.IntentMemoryRecall, Complexity: llm.ComplexityTrivial},
	})
	if strings.Contains(execution, "...") || strings.Contains(memory, "...") {
		t.Fatalf("label should not render a floating ellipsis column:\n%q\n%q", execution, memory)
	}
	if strings.Index(execution, "EXECUTION:C0") != strings.Index(memory, "MEMORY_RECALL:C0") {
		t.Fatalf("selectors not column-aligned (model tag must be fixed-width):\n%q\n%q", execution, memory)
	}

	early := formatExerciseRowLabel(llm.PromptOutcome{
		PromptIndex: 1, TotalPrompts: 135, Model: "m",
		Prompt: llm.ExercisePrompt{Intent: llm.IntentExecution, Complexity: llm.ComplexityTrivial},
	})
	late := formatExerciseRowLabel(llm.PromptOutcome{
		PromptIndex: 135, TotalPrompts: 135, Model: "m",
		Prompt: llm.ExercisePrompt{Intent: llm.IntentExecution, Complexity: llm.ComplexityTrivial},
	})
	if strings.Index(early, "EXECUTION:C0") != strings.Index(late, "EXECUTION:C0") {
		t.Fatalf("wide prompt counters not column-aligned:\n%q\n%q", early, late)
	}
}

func TestFormatPromptProgressPrefixAlignsScoreFields(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	quality := 0.84
	passLatency := promptLatencyColumns{LLM: "1.2s", Roboticus: "0.0s", Total: "1.2s"}
	failLatency := promptLatencyColumns{LLM: "30.0s", Roboticus: "0.0s", Total: "30.0s"}
	pass := formatPromptProgressPrefix(benchmarkStatusPass, "", &quality, passLatency)
	fail := formatPromptProgressPrefix(benchmarkStatusFail, "llm timeout", nil, failLatency)

	for _, want := range []string{"PASS", "0.84", "B-", "1.2s", "0.0s"} {
		if !strings.Contains(pass, want) {
			t.Fatalf("pass prefix missing %q: %q", want, pass)
		}
	}
	if strings.Contains(pass, "clean pass") {
		t.Fatalf("clean pass detail should be suppressed as redundant: %q", pass)
	}
	if strings.Contains(pass, "unknown") {
		t.Fatalf("blank pass detail should not render as unknown: %q", pass)
	}
	for _, want := range []string{"FAIL", "llm timeout", "--", "30.0s", "0.0s"} {
		if !strings.Contains(fail, want) {
			t.Fatalf("fail prefix missing %q: %q", want, fail)
		}
	}
	if strings.Contains(pass, "Q=") || strings.Contains(pass, "G=") || strings.Contains(fail, "Q=") || strings.Contains(fail, "G=") {
		t.Fatalf("progress rows should not repeat Q=/G= labels after headers:\n%q\n%q", pass, fail)
	}
	if len(pass) != len(fail) {
		t.Fatalf("prefix widths not aligned:\n%q (%d)\n%q (%d)", pass, len(pass), fail, len(fail))
	}
}

func TestRenderPromptProgressWrapsFailureDetails(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	out := captureStdout(t, func() {
		renderPromptProgress(llm.PromptOutcome{
			OutcomeClass: llm.ExerciseOutcomeInvalidRequest,
			LatencyMs:    1200,
			Err: errors.New(`llm error: all providers failed: provider test returned 400: ` +
				strings.Repeat("invalid request detail ", 12)),
		})
	})

	if !strings.Contains(out, "FAIL") || !strings.Contains(out, "invalid request detail") {
		t.Fatalf("failure detail was not rendered:\n%s", out)
	}
	prefix := formatPromptProgressPrefix(benchmarkStatusFail, formatOutcomeClass(llm.ExerciseOutcomeInvalidRequest), nil, formatPromptLatency(llm.PromptOutcome{LatencyMs: 1200}))
	wantContinuation := "\n" + strings.Repeat(" ", visibleStringWidth(prefix)+len(benchmarkResponseSeparator))
	if !strings.Contains(out, wantContinuation) {
		t.Fatalf("failure detail was not field-wrapped under the owning row:\n%s", out)
	}
	if strings.Contains(out, "all providers failed") {
		t.Fatalf("failure detail leaked wrapper chain:\n%s", out)
	}
}

func TestPrintPromptProgressWrapsResponseUnderResponseColumn(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	quality := 0.86
	prefix := formatPromptProgressPrefix(benchmarkStatusPass, "", &quality, formatPromptLatency(llm.PromptOutcome{LatencyMs: 5900, ModelLatencyMs: 5900}))
	rowPrefixWidth := 28
	t.Setenv("COLUMNS", fmt.Sprintf("%d", rowPrefixWidth+visibleStringWidth(prefix)+len(benchmarkResponseSeparator)+32))
	out := captureStdout(t, func() {
		printPromptProgressWithResponse(rowPrefixWidth, prefix, strings.Repeat("wrapped response ", 20), "")
	})
	wantContinuation := "\n" + strings.Repeat(" ", rowPrefixWidth+visibleStringWidth(prefix)+len(benchmarkResponseSeparator))
	if !strings.Contains(out, wantContinuation) {
		t.Fatalf("response continuation did not align under response column:\n%s", out)
	}
}

func TestPrintPromptProgressWrapsSuffixInsideResponseColumn(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	quality := 0.49
	prefix := formatPromptProgressPrefix(benchmarkStatusFail, "quality fail", &quality, formatPromptLatency(llm.PromptOutcome{LatencyMs: 95600, ModelLatencyMs: 95300}))
	rowPrefixWidth := 28
	availableResponseWidth := 34
	t.Setenv("COLUMNS", fmt.Sprintf("%d", rowPrefixWidth+visibleStringWidth(prefix)+len(benchmarkResponseSeparator)+availableResponseWidth))
	out := captureStdout(t, func() {
		printPromptProgressWithResponse(rowPrefixWidth, prefix, strings.Repeat("response text ", 12), "  [state: model missing]")
	})
	if !strings.Contains(out, "[state:") || !strings.Contains(out, "model missing]") {
		t.Fatalf("suffix was not rendered:\n%s", out)
	}
	wantContinuation := strings.Repeat(" ", rowPrefixWidth+visibleStringWidth(prefix)+len(benchmarkResponseSeparator))
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected wrapped response lines:\n%s", out)
	}
	for _, line := range lines[1:] {
		if !strings.HasPrefix(line, wantContinuation) {
			t.Fatalf("response suffix/continuation escaped response column:\n%s", out)
		}
	}
}

func TestPrintPromptProgressRendersSuffixAsResponseWhenPreviewEmpty(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	prefix := formatPromptProgressPrefix(benchmarkStatusFail, "quality fail", nil, formatPromptLatency(llm.PromptOutcome{LatencyMs: 1200}))
	out := captureStdout(t, func() {
		printPromptProgressWithResponse(0, prefix, "", "  [state: model missing]")
	})
	if !strings.Contains(out, benchmarkResponseSeparator+"[state: model missing]") {
		t.Fatalf("empty preview suffix should render as response-column content:\n%s", out)
	}
}

func TestPrintPromptProgressHardWrapsLongResponseTokens(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	quality := 0.86
	prefix := formatPromptProgressPrefix(benchmarkStatusPass, "", &quality, formatPromptLatency(llm.PromptOutcome{LatencyMs: 5900, ModelLatencyMs: 5900}))
	rowPrefixWidth := 28
	t.Setenv("COLUMNS", fmt.Sprintf("%d", rowPrefixWidth+visibleStringWidth(prefix)+len(benchmarkResponseSeparator)+30))
	out := captureStdout(t, func() {
		printPromptProgressWithResponse(rowPrefixWidth, prefix, strings.Repeat("x", 80), "")
	})
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if visibleStringWidth(line) > rowPrefixWidth+visibleStringWidth(prefix)+len(benchmarkResponseSeparator)+benchmarkMinResponseWidth {
			t.Fatalf("response line escaped its column width:\n%s", out)
		}
	}
}

func TestFormatPromptLatencyBreaksOutFrameworkTime(t *testing.T) {
	got := formatPromptLatency(llm.PromptOutcome{LatencyMs: 10900, ModelLatencyMs: 10800})
	want := promptLatencyColumns{LLM: "10.8s", Roboticus: "0.1s", Total: "10.9s"}
	if got != want {
		t.Fatalf("latency columns = %#v, want %#v", got, want)
	}
}

func TestRenderPromptProgressHeaderNamesLatencyAndRationaleColumns(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	out := captureStdout(t, func() { renderPromptProgressHeader(135) })
	for _, want := range []string{"ROW", "MODEL", "PROMPT", "STATE", "DETAIL", "LLM", "ROBOTICUS", "TOTAL", "RATIONALE"} {
		if !strings.Contains(out, want) {
			t.Fatalf("progress header missing %q:\n%s", want, out)
		}
	}
}

func TestPrintBenchmarkSectionTitleSeparatesHeaderFromContent(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	var out bytes.Buffer
	if err := printBenchmarkSectionTitle(&out, "Exercise plan"); err != nil {
		t.Fatalf("printBenchmarkSectionTitle: %v", err)
	}
	if got := out.String(); got != "  ▌ Exercise plan\n\n" {
		t.Fatalf("section title = %q, want header plus blank line", got)
	}
}

func TestExerciseTimingSectionsUseSharedSectionStyle(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	latencyOut := captureStdout(t, func() {
		printLatencyScorecard(map[string][]int64{"TOOL_USE": {95000}})
	})
	phaseOut := captureStdout(t, func() {
		printPhaseLatencyScorecard(map[string][]int64{"MODEL_INFERENCE": {95000}})
	})
	for name, out := range map[string]string{
		"latency": latencyOut,
		"phase":   phaseOut,
	} {
		if strings.Contains(out, "    ▌") {
			t.Fatalf("%s section used deeper bespoke indentation:\n%s", name, out)
		}
		if !strings.Contains(out, "  ▌ ") || !strings.Contains(out, "\n\n    Metric") {
			t.Fatalf("%s section missing shared title style or blank line before table:\n%s", name, out)
		}
	}
}

// Every data row must occupy the same column positions as the header.
//
// Encodes WHY: throughput used to be appended to the latency cell, making it
// roughly 15 characters against a column width of 8. fmt's %*s pads but never
// truncates, so rows reporting tok/s pushed TOTAL and RESPONSE right while rows
// without it stayed aligned. The table lost its columns precisely on the rows
// carrying the most information, and nothing failed. Asserting the prefix WIDTH
// is what catches an overflowing cell; asserting its content would not.
func TestFormatPromptProgressPrefix_WidthIsStableAcrossThroughput(t *testing.T) {
	quality := 0.86
	slowNoThroughput := formatPromptProgressPrefix(benchmarkStatusPass, "answered",
		&quality, promptLatencyColumns{LLM: "92.0s", Roboticus: "0.1s", Total: "92.0s"})
	fastWithThroughput := formatPromptProgressPrefix(benchmarkStatusPass, "answered",
		&quality, promptLatencyColumns{LLM: "1.2s", Tokens: "1234", Roboticus: "0.1s", Total: "1.3s"})

	if got, want := visibleStringWidth(fastWithThroughput), visibleStringWidth(slowNoThroughput); got != want {
		t.Fatalf("prefix width with throughput = %d, without = %d; a row reporting tok/s "+
			"must not shift the columns beside it\n  with:    %q\n  without: %q",
			got, want, fastWithThroughput, slowNoThroughput)
	}
}

// A pathologically large cell must be truncated rather than allowed to overflow,
// because one bad row would otherwise misalign the whole table.
func TestFormatPromptProgressPrefix_OverlongCellsAreTruncated(t *testing.T) {
	quality := 0.5
	normal := formatPromptProgressPrefix(benchmarkStatusPass, "answered", &quality,
		promptLatencyColumns{LLM: "1.2s", Tokens: "12", Roboticus: "0.1s", Total: "1.3s"})
	absurd := formatPromptProgressPrefix(benchmarkStatusPass, "answered", &quality,
		promptLatencyColumns{LLM: "123456.7s (999999 tok/s)", Tokens: "999999999", Roboticus: "0.1s", Total: "1.3s"})

	if visibleStringWidth(absurd) != visibleStringWidth(normal) {
		t.Fatalf("an oversized cell widened the row: %d vs %d\n  %q", visibleStringWidth(absurd), visibleStringWidth(normal), absurd)
	}
}

// A failed row must show the GRADER's reason, not the model's prose.
//
// Encodes WHY: the column showed the first ~80 characters of the response, which
// is unreadable at that width and answers nothing about the failure. The grader
// had already recorded the reason: "no code artifact found in the response" was
// sitting in stored evidence for every CODING row while the operator squinted at
// a sentence fragment trying to infer it.
func TestFormatExerciseFailureReason_PrefersTheGradersAccount(t *testing.T) {
	o := llm.PromptOutcome{
		Content: "The function above converts `s` to a []rune slice so that multi-byte Unicode characters are reversed correctly rather than having their individual bytes scrambled.",
		ArtifactEvidence: &llm.CodingArtifactEvidence{
			ArtifactFound:      false,
			QualitativeSummary: "no code artifact found in the response",
		},
	}
	got := formatExerciseRationale(o)
	if got != "no code artifact found in the response" {
		t.Fatalf("failure reason = %q; the grader's recorded reason must win over response prose", got)
	}
}

// Without a recorded reason the preview is still better than nothing, which is
// every non-CODING intent today.
func TestFormatExerciseFailureReason_FallsBackWhenNoReasonRecorded(t *testing.T) {
	o := llm.PromptOutcome{Content: "Which README? There could be several in the workspace."}
	if got := formatExerciseRationale(o); got == "" {
		t.Fatal("a row with no recorded grading reason rendered nothing at all")
	}
}

// A non-CODING failure must show the rubric's reasons, not the model's prose.
//
// Encodes WHY this case specifically: a TOOL_USE row scored 0.49 for asking which
// README was meant, and the row showed a fragment of that question. Nothing said
// the deduction was a missing tool call rather than a bad answer, so telling a
// model failure from a benchmark failure meant reading the prompt by hand.
func TestFormatExerciseFailureReason_ShowsRubricReasonsForNonCoding(t *testing.T) {
	o := llm.PromptOutcome{
		Content:        "Which README? There could be several in the workspace.",
		GradingReasons: []string{"tool expected, none made (+0.00 of a possible +0.20)", "concise: 54 chars within 200 (+0.15)"},
	}
	got := formatExerciseRationale(o)
	if !strings.Contains(got, "tool expected, none made") {
		t.Fatalf("failure reason = %q; the rubric's own account must win over response prose", got)
	}
}

// Only a clean A carries no rationale.
//
// The column exists to point at the rows worth arguing with, and explaining an A
// alongside every other row buries the deductions that are the reason to read the
// table at all. An A- is NOT that case: the minus means the row lost points, and
// why it lost them is precisely what the column is for. Suppressing on the whole
// A band would hide the deduction on every row in the 90-95 range.
func TestFormatExerciseRationale_SilentOnlyOnACleanA(t *testing.T) {
	o := llm.PromptOutcome{
		Quality:          0.97,
		GradingReasons:   []string{"tool credited on phrasing, ledger silent"},
		ArtifactEvidence: &llm.CodingArtifactEvidence{QualitativeSummary: "compiles, 20/20 oracle cases"},
	}
	if got := formatExerciseRationale(o); got != "" {
		t.Fatalf("rationale = %q for an A row; a row that lost no points has nothing to explain", got)
	}

	for _, q := range []float64{0.92, 0.82} {
		o.Quality = q
		if got := formatExerciseRationale(o); got == "" {
			t.Fatalf("quality %.2f (%s) lost points and must say why", q,
				modelbench.QualitativeGradeFromFraction(q))
		}
	}
}

// The coding benchmark's machine-derived summary outranks the generic rubric
// reasons, being the more specific account of the same failure.
func TestFormatExerciseFailureReason_CodingSummaryOutranksRubric(t *testing.T) {
	o := llm.PromptOutcome{
		Content:          "here is some prose",
		GradingReasons:   []string{"semantic hints 0% of 1 required (+0.00)"},
		ArtifactEvidence: &llm.CodingArtifactEvidence{QualitativeSummary: "no code artifact found in the response"},
	}
	if got := formatExerciseRationale(o); got != "no code artifact found in the response" {
		t.Fatalf("failure reason = %q; the machine-derived coding summary is the more specific account", got)
	}
}

// The waiting line reports the per-prompt wait AND the run total.
//
// They answer different questions and neither substitutes for the other: the
// per-prompt wait resets at every completed row, so it climbing is evidence THIS
// call is wedged, while the run total only says how far along the exercise is.
// Reporting the run total alone put a number beside "waiting on the model" that
// grows whether or not the model is progressing, which reads as a stuck call on
// every long run.
func TestExerciseActivity_ReportsPerPromptWaitAndRunTotal(t *testing.T) {
	var buf bytes.Buffer
	now := time.Now()
	a := &exerciseActivity{
		w:         &buf,
		total:     35,
		completed: 27,
		started:   now.Add(-13*time.Minute - 39*time.Second),
		waitSince: now.Add(-47 * time.Second),
	}
	a.draw()

	got := buf.String()
	for _, want := range []string{"47s", "13m39s"} {
		if !strings.Contains(got, want) {
			t.Fatalf("waiting line %q is missing %q; the per-prompt wait and the run total "+
				"are both needed to tell a wedged call from a long run", got, want)
		}
	}

	// The line names the row being WAITED ON, in the same form and column as a finished row's
	// index. Restating the completed count duplicated what the row above already said, and put
	// it in a column of its own so the live line read as a different kind of output.
	if !strings.Contains(got, "[28/35]") {
		t.Fatalf("waiting line %q does not name the row it is waiting on; with 27 scored the "+
			"pending row is 28", got)
	}
	if strings.Contains(got, "scored") {
		t.Fatalf("waiting line %q still restates the completed count, which the finished row "+
			"directly above it already shows", got)
	}
	label := formatExerciseRowLabel(llm.PromptOutcome{PromptIndex: 28, TotalPrompts: 35,
		Prompt: llm.ExercisePrompt{Intent: llm.IntentToolUse, Complexity: llm.ComplexityTrivial}})
	// Compared by DISPLAY width, not byte offset: the spinner is a 3-byte rune, so a byte
	// index disagrees with the column a reader actually sees.
	gotCol := visibleStringWidth(got[:strings.Index(got, "[28/35]")])
	labelCol := visibleStringWidth(label[:strings.Index(label, "[28/35]")])
	if gotCol != labelCol {
		t.Fatalf("index starts at column %d on the waiting line and %d on a finished row:\n%q\n%q",
			gotCol, labelCol, got, label)
	}
}

// A ledger fault is stated ON THE ROW, and survives the top-grade suppression.
//
// It was logged instead, and zerolog wrote a wall of red straight through the middle of the
// benchmark table: six identical ERR lines for one turn, interleaved with the spinner the
// activity indicator exists to keep un-interleaved. That reads as the application falling over
// when the actual impact is one row graded on less evidence than it should have been.
//
// It also outranks the clean-A suppression, because it is not explaining a deduction. It says the
// grade rests on signals that could not be read, which is precisely the row an operator must not
// take at face value, and a top score is where that warning is easiest to miss.
func TestFormatExerciseRationale_StatesALedgerFaultEvenOnATopGrade(t *testing.T) {
	o := llm.PromptOutcome{
		Quality:     0.97,
		LedgerFault: "3 tool call(s) unreadable, invisible to grading",
	}
	got := formatExerciseRationale(o)
	if got == "" {
		t.Fatal("an A row whose tool ledger could not be read reported nothing; the grade is " +
			"unsupported and the operator has no way to know")
	}

	// Without the fault the same row stays silent: this must not become a second reason to
	// explain a perfect score.
	o.LedgerFault = ""
	if quiet := formatExerciseRationale(o); quiet != "" {
		t.Fatalf("rationale = %q for a clean A; only the ledger fault earns an exception", quiet)
	}
}

// A run whose tool evidence went unread must not end looking clean.
//
// The per-row note is the precise surface, but in a 35-row table it scrolls past. This is the
// summary that stops a partly-ungraded run being read as a good one. It replaces a zerolog line
// per unreadable CALL, which wrote a wall of red through the table and made a bounded evidence
// gap look like the application collapsing, so it must stay ONE line per distinct fault with a
// count, not one per occurrence.
func TestWarnIfLedgerWasUnreadable_SummarizesOncePerRunWithCounts(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	same := "3 tool call(s) unreadable, invisible to grading"
	out := captureStdout(t, func() {
		warnIfLedgerWasUnreadable([]string{same, same, "tool ledger unreadable; graded on chat text alone"})
	})

	if !strings.Contains(out, "3 row(s) were graded without their tool evidence") {
		t.Fatalf("run summary did not state how many rows were affected:\n%s", out)
	}
	if !strings.Contains(out, "(x2)") {
		t.Fatalf("a repeated fault must collapse to one line with a count, not one line each:\n%s", out)
	}
	if strings.Count(out, same) != 1 {
		t.Fatalf("the repeated fault was printed more than once, which is the noise this replaces:\n%s", out)
	}

	// A clean run says nothing at all.
	if quiet := captureStdout(t, func() { warnIfLedgerWasUnreadable(nil) }); strings.TrimSpace(quiet) != "" {
		t.Fatalf("a run with no ledger fault printed %q", quiet)
	}
}

// A row that failed BEFORE grading says what happened, not that the grader was silent.
//
// The rejected-response and empty-response paths never reach the scorer, so GradingReasons is
// empty by construction. Reporting "no grading rationale recorded" there blamed the grader for a
// row it never saw, and put a defect-shaped message on an ordinary transport failure. The string
// is reserved for the case it was built for: a row that WAS scored, came in below top marks, and
// still could not say why.
func TestFormatExerciseRationale_UngradedRowNamesWhatHappened(t *testing.T) {
	rejected := llm.PromptOutcome{OutcomeClass: llm.ExerciseOutcomeResponseRejected}
	got := formatExerciseRationale(rejected)
	if strings.Contains(got, "no grading rationale recorded") {
		t.Fatalf("rationale = %q; the row was never graded, so this reads as a scorer defect "+
			"on what is really a rejected response", got)
	}
	if !strings.Contains(got, "not graded") {
		t.Fatalf("rationale = %q; must say the row was never scored", got)
	}

	// A row that WAS scored and still says nothing keeps the defect-shaped message.
	scored := llm.PromptOutcome{OutcomeClass: llm.ExerciseOutcomeCleanPass, Quality: 0.6}
	if got := formatExerciseRationale(scored); got != "no grading rationale recorded" {
		t.Fatalf("rationale = %q; a scored sub-A row with no reasons is a real scorer gap "+
			"and must still be called out", got)
	}
}

// The spinner glyph is coloured, and nothing else on the line is.
//
// It is the only moving thing on an otherwise static table, so colouring it is what makes "still
// working" readable at a glance. Colouring the text beside it would compete with the graded rows
// below, where colour already carries meaning. The colour goes through the theme rather than a raw
// escape so `--color never` and a piped writer stay clean, which is also what keeps the index
// column aligned: an escape sequence has bytes but no display width.
func TestExerciseActivity_SpinnerIsColouredAndTheRestIsNot(t *testing.T) {
	old := viper.GetString("color")
	viper.Set("color", "always")
	t.Cleanup(func() { viper.Set("color", old) })

	var buf bytes.Buffer
	a := &exerciseActivity{w: &buf, total: 35, completed: 4, started: time.Now(), waitSince: time.Now()}
	a.draw()
	got := buf.String()

	if !strings.Contains(got, "\x1b[") {
		t.Fatalf("waiting line carries no colour at all: %q", got)
	}
	// Everything from the index onward must be plain: colour past the glyph would compete with
	// the graded rows, where colour means something.
	tail := got[strings.Index(got, "[ 5/35]"):]
	if strings.Contains(tail, "\x1b[") {
		t.Fatalf("colour escapes appear after the spinner glyph: %q", tail)
	}

	viper.Set("color", "never")
	buf.Reset()
	a.draw()
	if plain := buf.String(); strings.Contains(plain, "\x1b[") {
		t.Fatalf("--color never still emitted escapes: %q", plain)
	}
}

// A measured throughput must never be displayed as zero.
//
// %.0f rounded every rate below 0.5 to "0", which reads as "this model produced nothing" on a row
// that plainly produced an answer. It is not a rare edge: a short reply after a long prefill on a
// local model is genuinely sub-1 tok/s when the rate is taken over total latency, and the slower
// the host the more rows it hits. Empty stays empty, because a provider reporting no token counts
// has nothing to show, and that is a different statement from a rate that rounds small.
func TestFormatTokensPerSec_NeverShowsAMeasuredRateAsZero(t *testing.T) {
	for _, tc := range []struct {
		name string
		rate float64
		want string
	}{
		{"unreported stays empty", 0, ""},
		{"negative is not a rate", -1, ""},
		{"the case observed: a short answer after a long prefill", 0.41, "0.4"},
		{"just under the rounding cliff", 0.49, "0.5"},
		{"local rows keep a decimal so neighbours stay distinct", 3.6, "3.6"},
		{"cloud throughput drops the decimal to fit the column", 47.4, "47"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := formatTokensPerSec(tc.rate)
			if got != tc.want {
				t.Fatalf("formatTokensPerSec(%v) = %q, want %q", tc.rate, got, tc.want)
			}
			if tc.rate > 0 && got == "0" {
				t.Fatalf("a measured rate of %v rendered as %q, which reads as no output at all", tc.rate, got)
			}
			if len(got) > benchmarkProgressTokensWidth {
				t.Fatalf("%q is %d chars against a %d-wide column; the row will shove TOTAL right",
					got, len(got), benchmarkProgressTokensWidth)
			}
		})
	}
}
