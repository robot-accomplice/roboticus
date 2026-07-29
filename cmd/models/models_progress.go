// Code organization: part of package models, split from models.go by responsibility (~500-line cap).

package models

import (
	"fmt"
	"os"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/modelbench"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/viper"
)

// renderPromptProgress is the OnPromptFn callback, invoked once per scored
// prompt AFTER the dispatch returns. It renders the ENTIRE result row in one
// write — "[N/M] MODEL INTENT:Cx  STATE … RESPONSE" — because the orchestrator
// exercises a local lane and N cloud lanes concurrently and calls this callback
// under a shared output mutex. Emitting the whole self-labeled row atomically is
// what keeps concurrent lanes from interleaving (and from closing each other's
// half-printed prefix line, which cross-wired the label and the response).
func renderPromptProgress(o llm.PromptOutcome) {
	// Yield the waiting line before writing, and let it redraw after. Nil-safe: a
	// run without an indicator (piped output) calls through directly.
	activeExerciseActivity.WithRowWrite(func() { renderPromptProgressRow(o) })
}

func renderPromptProgressRow(o llm.PromptOutcome) {
	latency := formatPromptLatency(o)
	// The row label (index, model tag, intent selector) is emitted HERE, by the
	// render callback the orchestrator invokes under its output mutex — not by a
	// separate pre-call print. `models exercise` runs a local lane plus N cloud
	// lanes concurrently; a split "print prefix now, close the line later" design
	// let one lane's result close another lane's prefix, cross-wiring the row
	// label and the response. Rendering the whole row in one atomic write keeps
	// each line self-labeled and un-interleavable.
	label := formatExerciseRowLabel(o)
	switch {
	case o.Err != nil:
		printPromptProgressWithResponse(
			0,
			label+formatPromptProgressPrefix(benchmarkStatusFail, formatOutcomeClass(o.OutcomeClass), nil, latency),
			formatExerciseFailureDetail(o),
			"",
		)
	case !o.Passed && strings.TrimSpace(o.Content) == "":
		// An empty response still has a grade to account for, and "" told the
		// operator nothing at all.
		printPromptProgressWithResponse(
			0,
			label+formatPromptProgressPrefix(benchmarkStatusFail, formatOutcomeClass(o.OutcomeClass), nil, latency),
			formatExerciseRationale(o),
			formatModelStateSummary(o.ModelStateEnd),
		)
	case !o.Passed:
		preview := formatExerciseRationale(o)
		printPromptProgressWithResponse(
			0,
			label+formatPromptProgressPrefix(benchmarkStatusFail, formatOutcomeClass(o.OutcomeClass), &o.Quality, latency),
			preview,
			formatModelStateSummary(o.ModelStateEnd),
		)
	default:
		preview := formatExerciseRationale(o)
		outcome := formatOutcomeClass(o.OutcomeClass)
		switch o.OutcomeClass {
		case llm.ExerciseOutcomeCleanPass:
			outcome = ""
		case llm.ExerciseOutcomeSlowPass:
			outcome = "slow"
		}
		printPromptProgressWithResponse(
			0,
			label+formatPromptProgressPrefix(benchmarkStatusPass, outcome, &o.Quality, latency),
			preview,
			"",
		)
	}
}

// formatExerciseRowLabel builds the self-contained "[N/M]  MODEL  INTENT:Cx"
// leading segment of a result row. It carries the model tag so concurrently
// exercised models (local lane + cloud lanes) are attributable on one stream,
// and it aligns to the ROW/MODEL/PROMPT header columns.
func formatExerciseRowLabel(o llm.PromptOutcome) string {
	totalDigits := max(len(fmt.Sprintf("%d", o.TotalPrompts)), 2)
	index := fmt.Sprintf("[%*d/%*d]", totalDigits, o.PromptIndex, totalDigits, o.TotalPrompts)
	selector := fmt.Sprintf("%s:C%d", o.Prompt.Intent.String(), int(o.Prompt.Complexity))
	return fmt.Sprintf(
		"%s%-*s  %-*s  %-*s  ",
		benchmarkFieldIndent,
		benchmarkProgressIndexWidth(o.TotalPrompts),
		index,
		benchmarkProgressModelWidth,
		shortModelLabel(o.Model),
		benchmarkProgressPromptWidth,
		truncateBenchmarkField(selector, benchmarkProgressPromptWidth),
	)
}

// shortModelLabel is the compact per-row model tag: the final path segment
// (dropping provider prefixes and a .gguf suffix), truncated to the MODEL column.
func shortModelLabel(model string) string {
	m := strings.TrimSpace(model)
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	m = strings.TrimSuffix(m, ".gguf")
	if m == "" {
		m = "?"
	}
	return truncateBenchmarkField(m, benchmarkProgressModelWidth)
}

func renderPromptProgressHeader(totalPrompts int) {
	theme := benchmarkCLITheme()
	indexWidth := benchmarkProgressIndexWidth(totalPrompts)
	header := fmt.Sprintf(
		"%s%-*s  %-*s  %-*s  %-*s  %-*s  %*s  %*s  %*s  %*s  %*s  %*s  %s",
		benchmarkFieldIndent,
		indexWidth,
		"ROW",
		benchmarkProgressModelWidth,
		"MODEL",
		benchmarkProgressPromptWidth,
		"PROMPT",
		benchmarkProgressStatusWidth,
		"STATE",
		benchmarkProgressOutcomeWidth,
		"DETAIL",
		benchmarkProgressQualityWidth,
		"Q",
		benchmarkProgressGradeWidth,
		"G",
		benchmarkProgressLLMWidth,
		"LLM",
		benchmarkProgressTokensWidth,
		"TOK/S",
		benchmarkProgressRuntimeWidth,
		"ROBOTICUS",
		benchmarkProgressTotalWidth,
		"TOTAL",
		"RATIONALE",
	)
	fmt.Println(theme.CLIMuted(header))
	fmt.Println(benchmarkFieldIndent + theme.CLIRule(visibleStringWidth(strings.TrimPrefix(header, benchmarkFieldIndent))))
}

func benchmarkProgressIndexWidth(totalPrompts int) int {
	totalDigits := max(len(fmt.Sprintf("%d", totalPrompts)), 2)
	return (2 * totalDigits) + 3
}

func exerciseStatus(status string) string {
	theme := benchmarkCLITheme()
	padded := fmt.Sprintf("%-*s", benchmarkProgressStatusWidth, status)
	switch status {
	case benchmarkStatusPass:
		return theme.CLISuccess(padded)
	case benchmarkStatusFail:
		return theme.CLIError(padded)
	default:
		return padded
	}
}

func formatPromptProgressPrefix(status, outcome string, quality *float64, latency promptLatencyColumns) string {
	outcome = strings.TrimSpace(outcome)
	if outcome != "" {
		outcome = formatOutcomeClass(llm.ExerciseOutcomeClass(outcome))
	}
	outcome = truncateBenchmarkField(outcome, benchmarkProgressOutcomeWidth)
	if strings.TrimSpace(outcome) == "" && status != benchmarkStatusPass {
		outcome = "failure"
	}
	qualityLabel := "--"
	gradeLabel := fmt.Sprintf("%*s", benchmarkProgressGradeWidth, "--")
	if quality != nil {
		qualityLabel = fmt.Sprintf("%.2f", *quality)
		gradeLabel = formatQualitativeGrade(modelbench.QualitativeGradeFromFraction(*quality))
	}
	return fmt.Sprintf(
		"%s  %-*s  %*s  %*s  %*s  %*s  %*s  %*s",
		exerciseStatus(status),
		benchmarkProgressOutcomeWidth,
		outcome,
		benchmarkProgressQualityWidth,
		qualityLabel,
		benchmarkProgressGradeWidth,
		gradeLabel,
		benchmarkProgressLLMWidth,
		truncateBenchmarkField(latency.LLM, benchmarkProgressLLMWidth),
		benchmarkProgressTokensWidth,
		truncateBenchmarkField(latency.Tokens, benchmarkProgressTokensWidth),
		benchmarkProgressRuntimeWidth,
		latency.Roboticus,
		benchmarkProgressTotalWidth,
		latency.Total,
	)
}

func benchmarkCLITheme() *core.Theme {
	return core.ResolveTheme(
		core.ParseColorMode(viper.GetString("color")),
		core.ParseThemeVariant(viper.GetString("theme")),
	)
}

func printPromptProgressWithResponse(rowPrefixWidth int, prefix, preview, suffix string) {
	response := strings.TrimSpace(preview)
	suffix = strings.TrimSpace(suffix)
	if suffix != "" {
		if response != "" {
			response += " "
		}
		response += suffix
	}
	lines := wrapExerciseField(response, benchmarkResponseWidth(rowPrefixWidth, prefix))
	if len(lines) == 0 {
		fmt.Printf("%s\n", prefix)
		return
	}
	fmt.Printf("%s%s%s\n", prefix, benchmarkResponseSeparator, lines[0])
	continuationPrefix := strings.Repeat(" ", rowPrefixWidth+visibleStringWidth(prefix)+len(benchmarkResponseSeparator))
	for _, line := range lines[1:] {
		fmt.Printf("%s%s\n", continuationPrefix, line)
	}
}

func benchmarkResponseWidth(rowPrefixWidth int, prefix string) int {
	columns := benchmarkTerminalColumns()
	width := columns - rowPrefixWidth - visibleStringWidth(prefix) - len(benchmarkResponseSeparator)
	if width < benchmarkMinResponseWidth {
		return benchmarkMinResponseWidth
	}
	if width > benchmarkMaxResponseWidth {
		return benchmarkMaxResponseWidth
	}
	return width
}

func benchmarkTerminalColumns() int {
	raw := strings.TrimSpace(os.Getenv("COLUMNS"))
	if raw == "" {
		return benchmarkDefaultTerminalWidth
	}
	columns, err := strconv.Atoi(raw)
	if err != nil || columns <= 0 {
		return benchmarkDefaultTerminalWidth
	}
	return columns
}

func visibleStringWidth(content string) int {
	return core.CLIVisibleWidth(content)
}

func formatExerciseFailureDetail(o llm.PromptOutcome) string {
	switch o.OutcomeClass {
	case llm.ExerciseOutcomeProviderTimeout:
		if o.PromptTimeoutMs > 0 {
			return "timeout after " + formatDurationMs(o.PromptTimeoutMs)
		}
		return "model call exceeded configured per-call timeout"
	case llm.ExerciseOutcomeProviderUnreachable:
		if summary := strings.TrimSpace(formatModelStateSummary(o.ModelStateEnd)); summary != "" {
			return summary
		}
		return "provider reachability failed"
	case llm.ExerciseOutcomeCreditExhausted:
		if o.Err != nil {
			return formatExercisePreview(o.Err.Error(), 160)
		}
		return "provider quota or credit exhausted"
	case llm.ExerciseOutcomeProviderSelection:
		if summary := strings.TrimSpace(formatModelStateSummary(o.ModelStateEnd)); summary != "" {
			return "no eligible measured target before provider call" + summary
		}
		return "no eligible measured target before provider call; check model policy or provider configuration"
	case llm.ExerciseOutcomeInvalidRequest,
		llm.ExerciseOutcomeProviderServerError,
		llm.ExerciseOutcomeModelUnavailable,
		llm.ExerciseOutcomeRunnerFailure,
		llm.ExerciseOutcomeTransportError:
		if o.Err != nil {
			return formatExercisePreview(compactBenchmarkError(o.Err.Error()), 260)
		}
	}
	if o.Err != nil {
		return formatExercisePreview(compactBenchmarkError(o.Err.Error()), 120)
	}
	return ""
}

func compactBenchmarkError(raw string) string {
	return llm.CompactProviderError(raw)
}

func formatDurationMs(ms int64) string {
	if ms <= 0 {
		return "0s"
	}
	return (time.Duration(ms) * time.Millisecond).String()
}

func formatExercisePreview(content string, maxRunes int) string {
	preview := strings.TrimSpace(stripANSIEscapeSequences(content))
	if preview == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range preview {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case r == '`':
			b.WriteByte('\'')
		case unicode.IsControl(r):
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	role, body := splitBenchmarkPreviewRole(strings.Join(strings.Fields(b.String()), " "))
	preview = body
	if preview == "" || maxRunes <= 0 {
		return formatBenchmarkPreviewRole(role) + preview
	}
	count := 0
	for idx := range preview {
		if count == maxRunes {
			return formatBenchmarkPreviewRole(role) + strings.TrimSpace(preview[:idx]) + benchmarkEllipsis
		}
		count++
	}
	return formatBenchmarkPreviewRole(role) + preview
}

func splitBenchmarkPreviewRole(content string) (string, string) {
	content = strings.TrimSpace(content)
	for _, role := range []string{"assistant", "user", "system", "tool"} {
		for _, token := range []string{
			"<|" + role + "|>",
			"<" + role + ">",
			role + ":",
			strings.ToUpper(role) + ":",
		} {
			if rest, ok := strings.CutPrefix(content, token); ok {
				return role, strings.TrimSpace(rest)
			}
		}
	}
	return "", content
}

func formatBenchmarkPreviewRole(role string) string {
	if role == "" {
		return ""
	}
	return benchmarkCLITheme().CLIRoleLabel(role)
}

func wrapExerciseField(content string, width int) []string {
	return core.CLIWrapField(content, width)
}

func stripANSIEscapeSequences(content string) string {
	return core.CLIStripANSI(content)
}

func formatOutcomeClass(class llm.ExerciseOutcomeClass) string {
	switch class {
	case "":
		return ""
	case llm.ExerciseOutcomeProviderTimeout:
		return "llm timeout"
	case llm.ExerciseOutcomeQualityGateFailure:
		return "quality fail"
	case llm.ExerciseOutcomeSlowPass:
		return "slow"
	case llm.ExerciseOutcomeCleanPass:
		return ""
	case llm.ExerciseOutcomeProviderServerError:
		return "llm error"
	case llm.ExerciseOutcomeProviderUnreachable:
		return "unreachable"
	case llm.ExerciseOutcomeCreditExhausted:
		return "no credits"
	case llm.ExerciseOutcomeAuthenticationFailure:
		return "auth fail"
	case llm.ExerciseOutcomeCircuitOpen:
		return "circuit open"
	case llm.ExerciseOutcomeProviderSelection:
		return "route fail"
	case llm.ExerciseOutcomeModelUnavailable:
		return "unavailable"
	case llm.ExerciseOutcomeTransportError:
		return "transport"
	case llm.ExerciseOutcomeValidityAmbiguous:
		return "ambiguous"
	case llm.ExerciseOutcomeEmptyResponse:
		return "empty"
	case llm.ExerciseOutcomeInvalidRequest:
		return "bad request"
	case llm.ExerciseOutcomeRunnerFailure:
		return "runner fail"
	default:
		return strings.ReplaceAll(string(class), "_", " ")
	}
}

type promptLatencyColumns struct {
	LLM       string
	Tokens    string
	Roboticus string
	Total     string
}

func formatPromptLatency(o llm.PromptOutcome) promptLatencyColumns {
	totalMs := o.LatencyMs
	llmMs := o.ModelLatencyMs
	if totalMs <= 0 && llmMs > 0 {
		totalMs = llmMs
	}
	if llmMs <= 0 && totalMs > 0 {
		llmMs = totalMs
	}
	roboticusMs := totalMs - llmMs
	if roboticusMs < 0 {
		roboticusMs = 0
	}
	// Surface the measured effective throughput alongside the model-latency column, so an
	// exercise run reports how FAST each model produces answers on this host (opt-in
	// throughput profiling), not just whether it passed.
	// Throughput gets its OWN column. Appending it to the latency cell made that
	// cell ~15 chars against a width of 8, and %*s pads but never truncates, so
	// every row carrying a tok/s suffix shoved TOTAL and RESPONSE right while rows
	// without one stayed put: the table lost its columns exactly when it had the
	// most to report.
	tokens := ""
	if o.TokensPerSec > 0 {
		tokens = fmt.Sprintf("%.0f", o.TokensPerSec)
	}
	return promptLatencyColumns{
		LLM:       formatBenchmarkSeconds(llmMs),
		Tokens:    tokens,
		Roboticus: formatBenchmarkSeconds(roboticusMs),
		Total:     formatBenchmarkSeconds(totalMs),
	}
}

func formatBenchmarkSeconds(ms int64) string {
	return fmt.Sprintf("%.1fs", float64(ms)/1000.0)
}

// formatExerciseFailureReason answers the question a failed row actually raises:
// why did this fail? It prefers the grader's own account over the model's prose.
//
// The column used to show the first ~80 characters of the response, which is
// unreadable at that width and answers nothing. Meanwhile the grader had already
// written down exactly why: "no code artifact found in the response" sat in the
// stored evidence for every CODING row while the terminal showed a truncated
// sentence fragment. That is the difference between an operator seeing "the model
// wrote no fenced block" and squinting at prose trying to infer it.
//
// Order matters: the coding benchmark's machine-derived summary is the most
// specific account available, then the rubric's per-expectation reasons, and only
// if the grader recorded nothing at all does the response preview stand in.
// formatExerciseRationale renders WHY a row scored below full marks. A clean A
// needs no explanation, so it gets none: the column exists to point at the rows
// worth arguing with, and a rationale beside every A is noise that hides them.
// An A- keeps its rationale, since the minus IS a deduction and the reason for it
// is exactly what the column is for.
func formatExerciseRationale(o llm.PromptOutcome) string {
	// A ledger fault outranks the top-grade suppression: it does not explain a deduction, it says
	// the grade rests on evidence that could not be read, and that is exactly the row an operator
	// must not take at face value.
	if o.LedgerFault == "" && modelbench.QualitativeGradeFromFraction(o.Quality) == modelbench.QualitativeGradeA {
		return ""
	}
	if o.ArtifactEvidence != nil && strings.TrimSpace(o.ArtifactEvidence.QualitativeSummary) != "" {
		return o.ArtifactEvidence.QualitativeSummary
	}
	if len(o.GradingReasons) > 0 {
		return strings.Join(o.GradingReasons, "; ")
	}
	// A sub-A row with no recorded reason. Say so rather than falling back to the
	// response: silence about the grading is itself the finding, and printing prose
	// here is what hid it before.
	return "no grading rationale recorded"
}
