// Code organization: part of package models, split from models.go by responsibility (~500-line cap).

package models

import (
	"fmt"
	"os"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/modelbench"
	"roboticus/internal/modelstate"
)

func formatModelStateSummary(snapshot *modelstate.Snapshot) string {
	if snapshot == nil || snapshot.StateClass == "" {
		return ""
	}
	switch snapshot.StateClass {
	case "ready", "provider_managed":
		return ""
	case "installed_not_loaded":
		return "  [state: installed, not loaded]"
	case "model_missing":
		return "  [state: model missing]"
	case "provider_unreachable":
		return "  [state: provider unreachable]"
	default:
		return "  [state: " + snapshot.StateClass + "]"
	}
}

// renderExerciseReport renders the final per-model scorecards AND the
// cross-model comparison table that puts the exercised models' scores
// in the context of ALL baselined models. The comparison table is
// non-negotiable regardless of how many models the operator exercised
// — a single model's 0.71 is uninterpretable without peer scores.
//
// Exercised models are marked with ★ in the comparison table so
// operators can see their fresh-run results against the historical
// baseline of other configured models.
func renderExerciseReport(report llm.ExerciseReport, scorecard, previousScorecard []db.ExerciseScorecardEntry, minQuality float64) {
	intents := canonicalExerciseIntents
	freshModelLatency := make(map[string]int64, len(report.Models))
	previousByModel := buildPreviousBenchmarkEvidence(previousScorecard)

	// Per-model detailed scorecards for the freshly-exercised models.
	for _, r := range report.Models {
		freshModelLatency[r.Model] = avgLatencyMs(r.Latencies)
		status := benchmarkStatusPass
		if r.Fail > 0 && r.Pass == 0 {
			status = benchmarkStatusFail
		} else if r.Fail > 0 {
			status = benchmarkStatusDegraded
		}
		grade := modelbench.QualitativeGradeFromFraction(r.AvgQuality)
		fmt.Println()
		_ = printBenchmarkSectionTitle(os.Stdout, r.Model)
		summaryRows := [][]string{
			{"Pass/Fail", fmt.Sprintf("%d / %d %s", r.Pass, r.Fail, status)},
			{"Avg Quality", fmt.Sprintf("%s %.2f %s", qualityBar(r.AvgQuality), r.AvgQuality, formatQualitativeGrade(grade))},
		}
		if previous, ok := previousByModel[r.Model]; ok && previous.Count > 0 {
			summaryRows = append(summaryRows, []string{"Grade change", formatQualitativeGradeChange(previous.AvgQuality, r.AvgQuality)})
		}
		cmdutil.OutputTable([]string{"Metric", "Value"}, summaryRows)

		var intentRows [][]string
		for _, intent := range intents {
			switch {
			case r.IntentAttempts[intent] == 0:
				intentRows = append(intentRows, []string{intent, core.CLIMissingMark, "not exercised"})
			case r.IntentEfficacyCounts[intent] == 0:
				intentRows = append(intentRows, []string{intent, core.CLIMissingMark, "excluded from efficacy"})
			default:
				q := r.IntentQuality[intent]
				gradeCell := formatQualitativeGrade(modelbench.QualitativeGradeFromFraction(q))
				if previous, ok := previousByModel[r.Model]; ok {
					if previousQ, ok := previous.Intent[intent]; ok {
						gradeCell = formatQualitativeGradeChange(previousQ, q)
					}
				}
				intentRows = append(intentRows, []string{intent, fmt.Sprintf("%.2f", q), gradeCell})
			}
		}
		cmdutil.OutputTable([]string{"Intent", "Quality", "Grade"}, intentRows)
		printLatencyScorecard(r.Latencies)
		printPhaseLatencyScorecard(r.PhaseLatencies)

		if baseline, ok := llm.LookupBaseline(r.Model); ok {
			_ = printBenchmarkField(os.Stdout, "Baseline", fmt.Sprintf("Eff=%.2f Cost=%.2f Avail=%.2f Loc=%.1f Conf=%.1f Spd=%.2f (%s)",
				baseline.Efficacy, baseline.Cost, baseline.Availability,
				baseline.Locality, baseline.Confidence, baseline.Speed, llm.BaselinePriorLabel))
		}

		if !r.Warmup.Skipped {
			if r.Warmup.ColdStartTimedOut {
				_ = printBenchmarkField(os.Stdout, "Cold-start", fmt.Sprintf(">%.0fs (timed out; actual value exceeds timeout)", float64(r.Warmup.ColdStartMs)/1000.0))
			} else {
				_ = printBenchmarkField(os.Stdout, "Cold-start", fmt.Sprintf("%.1fs", float64(r.Warmup.ColdStartMs)/1000.0))
			}
			marker := ""
			if !r.Warmup.WarmTransitionOK {
				marker = " (warm-up may not have taken; scored data may be unreliable)"
			}
			_ = printBenchmarkField(os.Stdout, "Warm-transition", fmt.Sprintf("%.1fs%s", float64(r.Warmup.WarmTransitionMs)/1000.0, marker))
		}
	}

	// Cross-model comparison — always rendered. Merge fresh results
	// with historical scorecard so operators see the exercised models
	// (★) in context of the full baselined landscape.
	rows := buildComparisonRows(report, scorecard)
	if len(rows) > 0 {
		for i := range rows {
			if rows[i].Exercised && rows[i].FreshEfficacyEvidence && rows[i].AvgLatencyMs == 0 {
				if avg, ok := freshModelLatency[rows[i].Model]; ok {
					rows[i].AvgLatencyMs = avg
				}
			}
		}
		printModelComparisonRows("Model Comparison (ranked by quality; ★ = exercised with efficacy evidence, ! = exercised but excluded from efficacy)", rows, true, false)
	}

	// Flag underperformers from THIS RUN (not historical) — the fresh
	// data is what the operator is acting on right now.
	if minQuality > 0 {
		var flagged []string
		for _, r := range report.Models {
			if r.AvgQuality > 0 && r.AvgQuality < minQuality {
				flagged = append(flagged, fmt.Sprintf("%s (%.0f%%)", r.Model, r.AvgQuality*100))
			}
		}
		if len(flagged) > 0 {
			_ = printBenchmarkField(os.Stdout, "Quality Threshold", fmt.Sprintf("models below %.0f%%", minQuality*100))
			rows := make([][]string, 0, len(flagged))
			for _, model := range flagged {
				rows = append(rows, []string{model})
			}
			cmdutil.OutputTable([]string{"Model"}, rows)
			_ = printBenchmarkField(os.Stdout, "Suggested command", "roboticus models remove <model>")
			fmt.Println()
		}
	}
}
