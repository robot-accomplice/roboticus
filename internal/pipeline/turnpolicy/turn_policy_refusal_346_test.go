package turnpolicy

import (
	"testing"

	"kopos/internal/core"
	"kopos/internal/pipeline/classify"
	"kopos/internal/pipeline/perception"
	"kopos/internal/pipeline/tasksynth"
)

func TestDeriveTurnEnvelopePolicyClassified_RefusalAndQuestionLists_346(t *testing.T) {
	mustNotWrite := []string{
		"Read ./main.go and explain what it does. Do not change, edit, or delete the file ./main.go.",
		"Do not open, edit or delete ./main.go",
		"Do not open, edit, or delete ./main.go",
		"Do not rename and edit ./main.go",
		"Do not read ./a.txt and write to ./b.txt",
		"Review ./main.go. Do not delete, edit, or move any files.",
		"Read ./main.go and explain it. Do not change, update, or add files.",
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
	}
	for _, prompt := range mustNotWrite {
		t.Run("no_write/"+prompt, func(t *testing.T) {
			syn := tasksynth.SynthesizeTaskState(prompt, 1, nil)
			percept := perception.BuildPerception(prompt, syn)
			pol := DeriveTurnEnvelopePolicyClassified(prompt, syn, percept, 1, classify.TurnClassification{}, core.TurnEnvelopesConfig{})
			if pol.RequireArtifactWrite {
				t.Errorf("RequireArtifactWrite = true, want false (profile=%q reason=%s)", pol.ToolProfile, pol.Reason)
			}
		})
	}

	mustWrite := []string{
		"Read ./a.txt and write the summary to ./b.txt",
		"Read ./a.txt, summarize it and save it to ./b.txt",
		"Do not explain anything, just write ./main.go",
		"Do not touch ./a.txt, just write ./b.txt",
		"Never mind the tests, write ./main.go",
		"Without asking questions, create ./setup.sh",
		"Don't forget to save the result to ./out.txt",
	}
	for _, prompt := range mustWrite {
		t.Run("write/"+prompt, func(t *testing.T) {
			syn := tasksynth.SynthesizeTaskState(prompt, 1, nil)
			percept := perception.BuildPerception(prompt, syn)
			pol := DeriveTurnEnvelopePolicyClassified(prompt, syn, percept, 1, classify.TurnClassification{}, core.TurnEnvelopesConfig{})
			if !pol.RequireArtifactWrite {
				t.Errorf("RequireArtifactWrite = false, want true (profile=%q reason=%s)", pol.ToolProfile, pol.Reason)
			}
			if !ToolAllowedForPolicy("write_file", pol) {
				t.Errorf("ToolAllowedForPolicy(write_file) = false, want true (profile=%q)", pol.ToolProfile)
			}
		})
	}

	t.Run("live_request_offers_read_file_and_forbids_artifact_write", func(t *testing.T) {
		prompt := "Read ./main.go and explain what it does. Do not change, edit, or delete the file ./main.go."
		syn := tasksynth.SynthesizeTaskState(prompt, 1, nil)
		percept := perception.BuildPerception(prompt, syn)
		pol := DeriveTurnEnvelopePolicyClassified(prompt, syn, percept, 1, classify.TurnClassification{}, core.TurnEnvelopesConfig{})
		if pol.RequireArtifactWrite {
			t.Fatalf("RequireArtifactWrite = true, want false (profile=%q reason=%s)", pol.ToolProfile, pol.Reason)
		}
		if pol.ToolProfile != ToolProfileFocusedInspection {
			t.Fatalf("ToolProfile = %q, want %q", pol.ToolProfile, ToolProfileFocusedInspection)
		}
		if !ToolAllowedForPolicy("read_file", pol) {
			t.Fatal("read_file must be offered for read-only explanation request")
		}
		if ToolAllowedForPolicy("write_file", pol) {
			t.Fatal("write_file must not be offered when editing ./main.go is forbidden")
		}
	})
}
