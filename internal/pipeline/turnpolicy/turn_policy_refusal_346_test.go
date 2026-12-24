package turnpolicy

import (
	"testing"

	"kopos/internal/core"
	"kopos/internal/pipeline/classify"
	"kopos/internal/pipeline/perception"
	"kopos/internal/pipeline/tasksynth"
)

func TestDeriveTurnEnvelopePolicyClassified_RefusalAndQuestionLists_346(t *testing.T) {
	// Pure refusals (#346, #348): never force a write, offer read_file, do not offer write_file.
	pureRefusals := []string{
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
	}
	for _, prompt := range pureRefusals {
		t.Run("pure_refusal/"+prompt, func(t *testing.T) {
			syn := tasksynth.SynthesizeTaskState(prompt, 1, nil)
			percept := perception.BuildPerception(prompt, syn)
			pol := DeriveTurnEnvelopePolicyClassified(prompt, syn, percept, 1, classify.TurnClassification{}, core.TurnEnvelopesConfig{})
			if pol.RequireArtifactWrite {
				t.Errorf("RequireArtifactWrite = true, want false (profile=%q reason=%s)", pol.ToolProfile, pol.Reason)
			}
			if !ToolAllowedForPolicy("read_file", pol) {
				t.Errorf("ToolAllowedForPolicy(read_file) = false, want true (profile=%q)", pol.ToolProfile)
			}
			if ToolAllowedForPolicy("write_file", pol) {
				t.Errorf("ToolAllowedForPolicy(write_file) = true, want false (profile=%q)", pol.ToolProfile)
			}
		})
	}

	// Non-write questions and descriptions (#346, #348): never force a write, read_file allowed.
	nonWriteQuestions := []string{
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
	}
	for _, prompt := range nonWriteQuestions {
		t.Run("no_write/"+prompt, func(t *testing.T) {
			syn := tasksynth.SynthesizeTaskState(prompt, 1, nil)
			percept := perception.BuildPerception(prompt, syn)
			pol := DeriveTurnEnvelopePolicyClassified(prompt, syn, percept, 1, classify.TurnClassification{}, core.TurnEnvelopesConfig{})
			if pol.RequireArtifactWrite {
				t.Errorf("RequireArtifactWrite = true, want false (profile=%q reason=%s)", pol.ToolProfile, pol.Reason)
			}
			if !ToolAllowedForPolicy("read_file", pol) {
				t.Errorf("ToolAllowedForPolicy(read_file) = false, want true (profile=%q)", pol.ToolProfile)
			}
		})
	}

	// Mixed refusal + positive write (#346, #348, #351): RequireArtifactWrite stays false (never
	// force a write when any refusal appears), while BOTH read_file and write_file are offered.
	mixedRefusalWrite := []string{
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
	for _, prompt := range mixedRefusalWrite {
		t.Run("mixed_refusal_write/"+prompt, func(t *testing.T) {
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

	// Unambiguous positive writes (#346, #348): RequireArtifactWrite == true, BOTH read_file
	// and write_file are allowed.
	mustWrite := []string{
		"Read ./a.txt and write the summary to ./b.txt",
		"Read ./a.txt, summarize it and save it to ./b.txt",
		"Don't forget to save the result to ./out.txt",
		"Can you read ./a.txt and write the summary to ./b.txt?",
		"Could you open ./a.txt and save a summary to ./b.txt?",
		"Would you please create ./setup.sh?",
		"I have a CSV at ./sales.csv, create a report from it.",
	}
	for _, prompt := range mustWrite {
		t.Run("write/"+prompt, func(t *testing.T) {
			syn := tasksynth.SynthesizeTaskState(prompt, 1, nil)
			percept := perception.BuildPerception(prompt, syn)
			pol := DeriveTurnEnvelopePolicyClassified(prompt, syn, percept, 1, classify.TurnClassification{}, core.TurnEnvelopesConfig{})
			if !pol.RequireArtifactWrite {
				t.Errorf("RequireArtifactWrite = false, want true (profile=%q reason=%s)", pol.ToolProfile, pol.Reason)
			}
			if !ToolAllowedForPolicy("read_file", pol) {
				t.Errorf("ToolAllowedForPolicy(read_file) = false, want true (profile=%q)", pol.ToolProfile)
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
