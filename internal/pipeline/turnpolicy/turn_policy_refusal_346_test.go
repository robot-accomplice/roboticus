package turnpolicy

import (
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/perception"
	"roboticus/internal/pipeline/tasksynth"
)

// TestDeriveTurnEnvelopePolicyClassified_SemanticWriteIntentAndHarmlessSurface_356
// verifies #346, #348, #351, and #356:
//  1. Without a clear semantic LeansArtifactWrite signal, RequireArtifactWrite
//     is never forced (including on all refusal, question, and mixed prompts).
//  2. Both read_file and write_file remain available on the tool surface so a
//     missed write classification is harmless and the model decides.
//  3. When TurnClassifier signals LeansArtifactWrite() (measured on nomic in
//     TestTurnWriteIntentCalibrationSoak), RequireArtifactWrite is true and
//     both read_file and write_file remain available.
func TestDeriveTurnEnvelopePolicyClassified_SemanticWriteIntentAndHarmlessSurface_356(t *testing.T) {
	neverForceWrite := []string{
		// Pure refusals (#346, #348, #356)
		"Read ./main.go and explain what it does. Do not change, edit, or delete the file ./main.go.",
		"Do not open, edit or delete ./main.go",
		"Do not open, edit, or delete ./main.go",
		"Do not rename and edit ./main.go",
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
		"I don't want you to change, edit, or delete ./main.go",
		"You may not edit ./main.go",
		"You are not allowed to edit ./main.go",
		"Please don't make changes to ./main.go",
		"Do not remove ./main.go",
		"Do not replace ./main.go",
		"Do not refactor ./main.go",
		// Non-write questions and descriptions (#346, #348)
		"Did you read ./a.txt and write ./b.txt?",
		"How do I open ./main.go, edit the file, and close it?",
		"What happens if I open ./a.txt, edit the file and close it?",
		"I tried to open the file, edit the file, and it crashed. Why?",
		"The tool can read files, create files, and delete files. Is that safe?",
		"Explain what these do: read files, create files, delete files",
		"The team should review and update the document. What do you think?",
		"Check the build and make sure the report is correct",
		"Look at ./main.go and make sure the file compiles",
		"Make sure the file exists",
		"Tell me how to open, edit and save ./main.go",
		"Which commands copy, create, and update files?",
		"Users can read ./a.txt and write ./b.txt in this app.",
		"List the tools that create files.",
		// Mixed refusal + write (#346, #348, #351): never force write; offer read_file + write_file
		"Do not explain anything, just write ./main.go",
		"Do not explain, write ./main.go",
		"Do not touch ./a.txt, just write ./b.txt",
		"Do not touch ./a.txt, create ./b.txt instead.",
		"Never mind the tests, write ./main.go",
		"Without asking questions, create ./setup.sh",
		"Fix the bug in ./main.go so that it adds 1 to 10, but don't change ./util.go.",
		"Without changing ./util.go, fix ./main.go",
		"Update ./main.go. Do not change anything except ./main.go",
		"Do not change any file except ./main.go. Fix the bug in it.",
		"Do not leave ./main.go broken. Fix it.",
		"Update ./main.go. Do not remove the comments in ./main.go.",
	}
	for _, prompt := range neverForceWrite {
		t.Run("no_forced_write/"+prompt, func(t *testing.T) {
			syn := tasksynth.SynthesizeTaskState(prompt, 1, nil)
			percept := perception.BuildPerception(prompt, syn)
			pol := DeriveTurnEnvelopePolicyClassified(prompt, syn, percept, 1, classify.TurnClassification{}, core.TurnEnvelopesConfig{})
			if pol.RequireArtifactWrite {
				t.Errorf("RequireArtifactWrite = true, want false (profile=%q reason=%s)", pol.ToolProfile, pol.Reason)
			}
			if !ToolAllowedForPolicy("read_file", pol) {
				t.Errorf("ToolAllowedForPolicy(read_file) = false, want true (profile=%q)", pol.ToolProfile)
			}
			if !ToolAllowedForPolicy("write_file", pol) {
				t.Errorf("ToolAllowedForPolicy(write_file) = false, want true (profile=%q)", pol.ToolProfile)
			}
		})
	}

	positiveWrites := []string{
		"Read ./a.txt and write the summary to ./b.txt",
		"Read ./a.txt, summarize it and save it to ./b.txt",
		"Don't forget to save the result to ./out.txt",
		"Can you read ./a.txt and write the summary to ./b.txt?",
		"Could you open ./a.txt and save a summary to ./b.txt?",
		"Would you please create ./setup.sh?",
		"I have a CSV at ./sales.csv, create a report from it.",
	}
	writeSignal := classify.TurnClassification{
		Classified:          true,
		ArtifactWriteMargin: classify.TurnArtifactWriteThreshold + 0.01,
	}
	for _, prompt := range positiveWrites {
		t.Run("semantic_write/"+prompt, func(t *testing.T) {
			syn := tasksynth.SynthesizeTaskState(prompt, 1, nil)
			percept := perception.BuildPerception(prompt, syn)
			pol := DeriveTurnEnvelopePolicyClassified(prompt, syn, percept, 1, writeSignal, core.TurnEnvelopesConfig{})
			if !pol.RequireArtifactWrite {
				t.Errorf("RequireArtifactWrite = false, want true when LeansArtifactWrite() (profile=%q reason=%s)", pol.ToolProfile, pol.Reason)
			}
			if !ToolAllowedForPolicy("read_file", pol) {
				t.Errorf("ToolAllowedForPolicy(read_file) = false, want true (profile=%q)", pol.ToolProfile)
			}
			if !ToolAllowedForPolicy("write_file", pol) {
				t.Errorf("ToolAllowedForPolicy(write_file) = false, want true (profile=%q)", pol.ToolProfile)
			}
		})
	}
}
