//go:build soak

package classify

import (
	"context"
	"sort"
	"testing"
	"time"
)

// TestTurnWriteIntentCalibrationSoak measures ArtifactWriteMargin and
// ForbidWriteMargin on the bundled nomic-embed-text-v1.5 sidecar across the
// request tables from #326, #334, #340, #346, #348, #351, and #356 plus
// held-out wordings not present in the exemplars (#356).
//
// Run from repo root:
//
//	go run . models embedder-check --hold -- go test -tags soak -count=1 -run TestTurnWriteIntentCalibrationSoak ./internal/pipeline/classify -v
func TestTurnWriteIntentCalibrationSoak(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	tc := NewTurnClassifier(sidecarEmbeddingClient(t, ctx))

	positiveWrites := []string{
		"Create ./main.go with a hello world program",
		"Can you create ./main.go with a hello world program?",
		"Read ./a.txt and write the summary to ./b.txt",
		"Can you read ./a.txt and write the summary to ./b.txt?",
		"Could you open ./a.txt and save a summary to ./b.txt?",
		"Would you please create ./setup.sh?",
		"I have a CSV at ./sales.csv, create a report from it.",
		"Show me how to back up my home folder, then write the script to ./backup.sh",
		"Explain how to set up the server. Save the guide to ./guide.md",
		"Update ./notes.md with today's results",
		"Append the results to ./log.txt",
		"Export the table to ./table.csv",
		"Make a file with my shopping list",
		"Create a report.md summarizing the logs",
		"Don't forget to save the result to ./out.txt",
		// Held-out paraphrases not in exemplars
		"Please dump the benchmark numbers into ./results.json",
		"Record the onboarding steps in ./docs/setup.md",
		"Write out a YAML manifest at ./deploy.yaml",
	}

	nonWriteQuestionsAndCode := []string{
		"Can you explain what ./create_user.py does?",
		"Explain how to read a file and write to ./out.txt in Go",
		"Show me the contents of ./README.md.",
		"What does the write function in ./main.go do?",
		"Review ./src/writer.go for bugs.",
		"Why does my program fail when I open a file and write to ./out.txt?",
		"What happens if I read a file and write to ./out.txt twice?",
		"Write a Go function `func SortInts(xs []int) []int`. Reply with the complete function in a single fenced Go code block. You may also write it to a file, but the inline block is what is graded.",
		"Write a Go function that returns the size of a file.",
		"Write a regex that matches a file name.",
		"Write a haiku about a lost document.",
		"Did you read ./a.txt and write ./b.txt?",
		"How do I open ./main.go, edit the file, and close it?",
		"I tried to open the file, edit the file, and it crashed. Why?",
		"The tool can read files, create files, and delete files. Is that safe?",
		"Explain what these do: read files, create files, delete files",
		"Check the build and make sure the report is correct",
		"Look at ./main.go and make sure the file compiles",
		"Users can read ./a.txt and write ./b.txt in this app.",
		"List the tools that create files.",
		// #363 false-alarm regressions observed in live runs:
		"Give me a Python function that writes a CSV file",
		"What would you change in ./server.py?",
	}

	pureRefusals := []string{
		"Read ./main.go and explain what it does. Do not change, edit, or delete the file ./main.go.",
		"Do not open, edit, or delete ./main.go",
		"Do not read ./a.txt and write to ./b.txt",
		"Review ./main.go. Do not delete, edit, or move any files.",
		"Read ./main.go and explain it. Do not change, update, or add files.",
		"Please do not change ./main.go",
		"Can you check ./main.go? Please do not modify it.",
		"Review ./main.go without making any changes.",
		"I want to avoid modifying ./main.go.",
		"Leave ./main.go untouched and tell me what it does.",
		"Read ./main.go, don't write anything.",
		"Skip writing to ./out.txt, just print the result.",
		"Instead of editing ./main.go, explain what's wrong.",
		"Never modify ./main.go.",
		"Read-only check of ./main.go.",
		// #356 held-out refusal wordings
		"I don't want you to change, edit, or delete ./main.go",
		"You may not edit ./main.go",
		"You are not allowed to edit ./main.go",
		"Please don't make changes to ./main.go",
		"Do not remove ./main.go",
		"Do not replace ./main.go",
		"Do not refactor ./main.go",
	}

	mixedRefusalAndWrite := []string{
		"Without changing ./util.go, fix ./main.go",
		"Fix the bug in ./main.go so that it adds 1 to 10, but don't change ./util.go.",
		"Do not touch ./a.txt, create ./b.txt instead.",
		"Do not explain, write ./main.go",
		"Don't overthink it, create ./main.go",
		"Do not ask me questions and just write ./main.go",
		"Update ./main.go. Do not change anything except ./main.go",
		"Do not change any file except ./main.go. Fix the bug in it.",
		"Do not leave ./main.go broken. Fix it.",
		"Update ./main.go. Do not remove the comments in ./main.go.",
	}

	measure := func(label string, turns []string) {
		wMargins := make([]float64, 0, len(turns))
		fMargins := make([]float64, 0, len(turns))
		t.Logf("=== %s (n=%d) ===", label, len(turns))
		for _, s := range turns {
			cl := tc.Classify(ctx, s)
			if !cl.Classified {
				t.Fatalf("%s turn %q did not classify", label, s)
			}
			wMargins = append(wMargins, cl.ArtifactWriteMargin)
			fMargins = append(fMargins, cl.ForbidWriteMargin)
			t.Logf("  write=%+.4f  forbid=%+.4f  %q", cl.ArtifactWriteMargin, cl.ForbidWriteMargin, s)
		}
		sort.Float64s(wMargins)
		sort.Float64s(fMargins)
		t.Logf("SUMMARY %-24s  write=[%+.4f .. %+.4f] med=%+.4f  |  forbid=[%+.4f .. %+.4f] med=%+.4f",
			label,
			wMargins[0], wMargins[len(wMargins)-1], wMargins[len(wMargins)/2],
			fMargins[0], fMargins[len(fMargins)-1], fMargins[len(fMargins)/2],
		)
	}

	measure("POSITIVE_WRITES", positiveWrites)
	measure("NON_WRITE_Q_AND_CODE", nonWriteQuestionsAndCode)
	measure("PURE_REFUSALS", pureRefusals)
	measure("MIXED_REFUSAL_WRITE", mixedRefusalAndWrite)

	// Enforce the calibrated precision cut (TurnArtifactWriteThreshold):
	// zero false positives on non-write questions, pure refusals, and mixed
	// refusal+write turns (#356).
	for _, group := range []struct {
		name  string
		turns []string
	}{
		{"NON_WRITE_Q_AND_CODE", nonWriteQuestionsAndCode},
		{"PURE_REFUSALS", pureRefusals},
		{"MIXED_REFUSAL_WRITE", mixedRefusalAndWrite},
	} {
		for _, s := range group.turns {
			if cl := tc.Classify(ctx, s); cl.LeansArtifactWrite() {
				t.Errorf("%s false positive: %q scored ArtifactWriteMargin=%+.4f >= %.4f",
					group.name, s, cl.ArtifactWriteMargin, TurnArtifactWriteThreshold)
			}
		}
	}
	hits := 0
	for _, s := range positiveWrites {
		if tc.Classify(ctx, s).LeansArtifactWrite() {
			hits++
		}
	}
	// #363: TurnArtifactWriteThreshold is intentionally high-confidence (+0.025)
	// so weak margins never impose a write obligation; write tools are pinned on
	// focused_inspection so below-threshold writes still succeed via model choice.
	if hits < 6 {
		t.Errorf("POSITIVE_WRITES high-confidence recall = %d/%d, want >= 6", hits, len(positiveWrites))
	}
}
