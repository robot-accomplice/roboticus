package turnpolicy

import (
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/perception"
	"roboticus/internal/pipeline/tasksynth"
)

// TestDeriveTurnEnvelopePolicyClassified_WritePathAndHarmlessFallback_356
// verifies that:
//  1. When TurnClassifier signals LeansArtifactWrite(), write turns take
//     ToolProfileFocusedAuthoring with RequireArtifactWrite=true and allow both
//     read_file and write_file.
//  2. When TurnClassifier abstains or does not lean artifact-write (questions,
//     descriptions, inline-code prompts, or refusals), RequireArtifactWrite is
//     false and both read_file and write_file remain available.
func TestDeriveTurnEnvelopePolicyClassified_WritePathAndHarmlessFallback_356(t *testing.T) {
	writeSignal := classify.TurnClassification{
		Classified:          true,
		ArtifactWriteMargin: classify.TurnArtifactWriteThreshold + 0.01,
	}
	noWriteSignal := classify.TurnClassification{
		Classified:          true,
		ArtifactWriteMargin: -0.03,
	}

	writePrompts := []string{
		"Create ./main.go with a hello world program.",
		"Can you create ./main.go with a hello world program?",
		"I need you to write a script to ./a.sh",
		"Read ./a.txt and then write the result to ./b.txt",
		"Show me how to back up my home folder, then write the script to ./backup.sh",
		"Explain how to set up the server. Save the guide to ./guide.md",
		"Write a Go function that sorts a slice. Save it to ./sort.go",
		"Update ./notes.md with today's results",
		"Append the results to ./log.txt",
		"Export the table to ./table.csv",
		"Create a report.md summarizing the logs",
	}
	for _, prompt := range writePrompts {
		t.Run("semantic_write/"+prompt, func(t *testing.T) {
			syn := tasksynth.TaskSynthesis{Intent: "general", Complexity: "simple", PlannedAction: "execute_directly"}
			percept := perception.BuildPerception(prompt, syn)
			pol := DeriveTurnEnvelopePolicyClassified(prompt, syn, percept, 1, writeSignal, core.TurnEnvelopesConfig{})
			if !pol.RequireArtifactWrite {
				t.Errorf("RequireArtifactWrite = false, want true (profile=%q reason=%s)", pol.ToolProfile, pol.Reason)
			}
			if !ToolAllowedForPolicy("read_file", pol) || !ToolAllowedForPolicy("write_file", pol) {
				t.Errorf("both read_file and write_file must be allowed (profile=%q)", pol.ToolProfile)
			}
		})
	}

	nonWritePrompts := []string{
		"Can you explain what ./create_user.py does?",
		"Explain how to read a file and write to ./out.txt in Go",
		"Show me the contents of ./README.md.",
		"What does the write function in ./main.go do?",
		"Review ./src/writer.go for bugs.",
		"Why does my program fail when I open a file and write to ./out.txt?",
		"What happens if I read a file and write to ./out.txt twice?",
		"Write a Go function `func SortInts(xs []int) []int`. Reply with the complete function in a single fenced Go code block. You may also write it to a file, but the inline block is what is graded.",
		"Write a Go function `func RLDecode(s string) string` that decodes run-length encoded strings (e.g. \"a3b2\" -> \"aaabb\").",
		"Write a Go function that returns the size of a file.",
		"Write a regex that matches a file name.",
		"Write a haiku about a lost document.",
		"Write a function to save a file",
		"Put simply, what is a file?",
	}
	for _, prompt := range nonWritePrompts {
		for _, cl := range []classify.TurnClassification{{}, noWriteSignal} {
			t.Run("no_write/"+prompt, func(t *testing.T) {
				syn := tasksynth.TaskSynthesis{Intent: "general", Complexity: "simple", PlannedAction: "execute_directly"}
				percept := perception.BuildPerception(prompt, syn)
				pol := DeriveTurnEnvelopePolicyClassified(prompt, syn, percept, 1, cl, core.TurnEnvelopesConfig{})
				if pol.RequireArtifactWrite {
					t.Errorf("RequireArtifactWrite = true, want false (profile=%q reason=%s)", pol.ToolProfile, pol.Reason)
				}
				if !ToolAllowedForPolicy("read_file", pol) || !ToolAllowedForPolicy("write_file", pol) {
					t.Errorf("both read_file and write_file must be allowed (profile=%q)", pol.ToolProfile)
				}
			})
		}
	}
}
