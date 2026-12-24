package turnpolicy

import (
	"testing"

	"kopos/internal/core"
	"kopos/internal/pipeline/classify"
	"kopos/internal/pipeline/perception"
	"kopos/internal/pipeline/tasksynth"
	"kopos/internal/pipeline/turntext"
)

func TestDeriveTurnEnvelopePolicyClassified_WriteAtAnyNamedPathRequiresArtifactWrite(t *testing.T) {
	cases := []struct {
		name              string
		prompt            string
		wantProfile       ToolProfile
		wantWriteRequired bool
		wantWriteTool     bool
	}{
		{
			name:              "shell script at relative path without word file",
			prompt:            "Write a shell script to ./disk_check.sh that checks disk usage and alerts if any partition is over 90%.",
			wantProfile:       ToolProfileFocusedAuthoring,
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "shell script with word file",
			prompt:            "Write a shell script file to ./disk_check.sh that checks disk usage and alerts if any partition is over 90%.",
			wantProfile:       ToolProfileFocusedAuthoring,
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "markdown checklist at relative path",
			prompt:            "Write a checklist to ./disk_check.md that checks disk usage.",
			wantProfile:       ToolProfileFocusedAuthoring,
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "go source file at relative path",
			prompt:            "Create ./main.go with a hello world program.",
			wantProfile:       ToolProfileFocusedAuthoring,
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "save as bare script name",
			prompt:            "Save as disk_check.sh",
			wantProfile:       ToolProfileFocusedAuthoring,
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "polite can you create path",
			prompt:            "Can you create ./main.go with a hello world program?",
			wantProfile:       ToolProfileFocusedAuthoring,
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "polite I need you to write script to path",
			prompt:            "I need you to write a script to ./a.sh",
			wantProfile:       ToolProfileFocusedAuthoring,
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "read then write to path",
			prompt:            "Read ./a.txt and then write the result to ./b.txt",
			wantProfile:       ToolProfileFocusedAuthoring,
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "polite question about create_user.py stays read-only",
			prompt:            "Can you explain what ./create_user.py does?",
			wantProfile:       ToolProfileFocusedInspection,
			wantWriteRequired: false,
			wantWriteTool:     false,
		},
		{
			name:              "explain how-to question mentioning write to path stays read-only",
			prompt:            "Explain how to read a file and write to ./out.txt in Go",
			wantProfile:       ToolProfileFocusedInspection,
			wantWriteRequired: false,
			wantWriteTool:     false,
		},
		{
			name:              "read-only inspection of readme stays focused_inspection",
			prompt:            "Show me the contents of ./README.md.",
			wantProfile:       ToolProfileFocusedInspection,
			wantWriteRequired: false,
			wantWriteTool:     false,
		},
		{
			name:              "question about file whose name contains create stays read-only",
			prompt:            "Explain what ./create_user.py does.",
			wantProfile:       ToolProfileFocusedInspection,
			wantWriteRequired: false,
			wantWriteTool:     false,
		},
		{
			name:              "question about write function in path stays read-only",
			prompt:            "What does the write function in ./main.go do?",
			wantProfile:       ToolProfileFocusedInspection,
			wantWriteRequired: false,
			wantWriteTool:     false,
		},
		{
			name:              "review source file for bugs stays read-only",
			prompt:            "Review ./src/writer.go for bugs.",
			wantProfile:       ToolProfileFocusedInspection,
			wantWriteRequired: false,
			wantWriteTool:     false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			syn := tasksynth.TaskSynthesis{Intent: "general", Complexity: "simple", PlannedAction: "execute_directly"}
			percept := perception.BuildPerception(tc.prompt, syn)
			pol := DeriveTurnEnvelopePolicyClassified(tc.prompt, syn, percept, 1, classify.TurnClassification{}, core.TurnEnvelopesConfig{})

			if pol.ToolProfile != tc.wantProfile {
				t.Errorf("ToolProfile = %q, want %q (reason: %s)", pol.ToolProfile, tc.wantProfile, pol.Reason)
			}
			if pol.RequireArtifactWrite != tc.wantWriteRequired {
				t.Errorf("RequireArtifactWrite = %v, want %v", pol.RequireArtifactWrite, tc.wantWriteRequired)
			}
			if got := ToolAllowedForPolicy("write_file", pol); got != tc.wantWriteTool {
				t.Errorf("ToolAllowedForPolicy(write_file) = %v, want %v (profile=%q)", got, tc.wantWriteTool, pol.ToolProfile)
			}
		})
	}
}

func TestDeriveTurnEnvelopePolicyClassified_InlineCodeAndNonPathPhrasesDoNotRequireWrite(t *testing.T) {
	prompts := []string{
		"Write a Go function `func RLDecode(s string) string` that decodes run-length encoded strings (e.g. \"a3b2\" -> \"aaabb\"). Reply with the complete function in a single fenced Go code block.",
		"Write a Go function `func Eval(expr string) string` that evaluates integer arithmetic expressions with + - * / and parentheses. Reply with the complete function in a single fenced Go code block.",
		"Write a haiku about and/or logic.",
		"Create a summary of node.js for me.",
	}
	for _, prompt := range prompts {
		if turntext.LooksLikeFilesystemAuthoringTurn(prompt) {
			t.Errorf("LooksLikeFilesystemAuthoringTurn(%q) = true, want false", prompt)
		}
		syn := tasksynth.TaskSynthesis{Intent: "general", Complexity: "moderate", PlannedAction: "execute_directly"}
		percept := perception.BuildPerception(prompt, syn)
		pol := DeriveTurnEnvelopePolicyClassified(prompt, syn, percept, 1, classify.TurnClassification{}, core.TurnEnvelopesConfig{})
		if pol.RequireArtifactWrite {
			t.Errorf("prompt %q unexpectedly set RequireArtifactWrite=true (profile=%q reason=%s)", prompt, pol.ToolProfile, pol.Reason)
		}
	}
}

func TestDeriveTurnEnvelopePolicyClassified_ClauseAwareWritePolicy_326_327(t *testing.T) {
	cases := []struct {
		name              string
		prompt            string
		wantWriteRequired bool
		wantWriteTool     bool
	}{
		// #326 table
		{
			name:              "326: show me how to ..., then write to path",
			prompt:            "Show me how to back up my home folder, then write the script to ./backup.sh",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "326: explain how to ... . Save guide to path",
			prompt:            "Explain how to set up the server. Save the guide to ./guide.md",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "326: can you show me how to ... and create ./main.go",
			prompt:            "Can you show me how to parse JSON in Go and create ./main.go with a working example?",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "326: why does my program fail when I open a file and write to ./out.txt",
			prompt:            "Why does my program fail when I open a file and write to ./out.txt?",
			wantWriteRequired: false,
			wantWriteTool:     false,
		},
		{
			name:              "326: what happens if I read a file and write to ./out.txt twice",
			prompt:            "What happens if I read a file and write to ./out.txt twice?",
			wantWriteRequired: false,
			wantWriteTool:     false,
		},
		{
			name:              "326: explain deployment steps. Then create ./deploy.sh",
			prompt:            "Explain the deployment steps. Then create ./deploy.sh that does it.",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		// #327 table
		{
			name:              "327: recorded coding prompt with optional write",
			prompt:            "Write a Go function `func SortInts(xs []int) []int`. Reply with the complete function in a single fenced Go code block. You may also write it to a file, but the inline block is what is graded.",
			wantWriteRequired: false,
			wantWriteTool:     true,
		},
		{
			name:              "327: recorded coding prompt without optional sentence",
			prompt:            "Write a Go function `func SortInts(xs []int) []int`. Reply with the complete function in a single fenced Go code block.",
			wantWriteRequired: false,
			wantWriteTool:     true,
		},
		{
			name:              "327: refusal do not write it to a file",
			prompt:            "Write a Go function that sorts a slice. Do not write it to a file.",
			wantWriteRequired: false,
			wantWriteTool:     true,
		},
		{
			name:              "327: size of a file (prepositional phrase)",
			prompt:            "Write a Go function that returns the size of a file.",
			wantWriteRequired: false,
			wantWriteTool:     true,
		},
		{
			name:              "327: regex matching a file name",
			prompt:            "Write a regex that matches a file name.",
			wantWriteRequired: false,
			wantWriteTool:     true,
		},
		{
			name:              "327: haiku about a lost document",
			prompt:            "Write a haiku about a lost document.",
			wantWriteRequired: false,
			wantWriteTool:     true,
		},
		{
			name:              "327: write Go function then save to ./sort.go",
			prompt:            "Write a Go function that sorts a slice. Save it to ./sort.go",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "327: create a note about the meeting still requires write",
			prompt:            "Create a note about the meeting",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "327: write the summary to a file still requires write",
			prompt:            "Write the summary to a file",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			syn := tasksynth.TaskSynthesis{Intent: "general", Complexity: "simple", PlannedAction: "execute_directly"}
			percept := perception.BuildPerception(tc.prompt, syn)
			pol := DeriveTurnEnvelopePolicyClassified(tc.prompt, syn, percept, 1, classify.TurnClassification{}, core.TurnEnvelopesConfig{})

			if pol.RequireArtifactWrite != tc.wantWriteRequired {
				t.Errorf("RequireArtifactWrite = %v, want %v (profile=%q reason=%s)", pol.RequireArtifactWrite, tc.wantWriteRequired, pol.ToolProfile, pol.Reason)
			}
			if got := ToolAllowedForPolicy("write_file", pol); got != tc.wantWriteTool {
				t.Errorf("ToolAllowedForPolicy(write_file) = %v, want %v (profile=%q)", got, tc.wantWriteTool, pol.ToolProfile)
			}
		})
	}
}

func TestDeriveTurnEnvelopePolicyClassified_ClauseWriteVerbsAndRefusalScope_334(t *testing.T) {
	cases := []struct {
		name              string
		prompt            string
		wantWriteRequired bool
		wantWriteTool     bool
	}{
		// Table 1 (regressions)
		{
			name:              "334: create main.go, but do not create any tests",
			prompt:            "Create ./main.go, but do not create any tests.",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "334: write out.txt without creating a backup",
			prompt:            "Write ./out.txt without creating a backup.",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "334: update notes.md with today's results",
			prompt:            "Update ./notes.md with today's results",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "334: add a section on testing to README.md",
			prompt:            "Add a section on testing to README.md",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "334: create a detailed project status report",
			prompt:            "Create a detailed project status report.",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "334: create a comprehensive onboarding document",
			prompt:            "Create a comprehensive onboarding document",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "334: generate the quarterly report and save it",
			prompt:            "Generate the quarterly report and save it",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "334: please write me a README file",
			prompt:            "Please write me a README file",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "334: create a Python script file that prints hello",
			prompt:            "Create a Python script file that prints hello",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		// Table 2 (additional verbs & false positives)
		{
			name:              "334: edit main.go to add a comment",
			prompt:            "Edit ./main.go to add a comment",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "334: append the results to ./log.txt",
			prompt:            "Append the results to ./log.txt",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "334: put the results in ./out.csv",
			prompt:            "Put the results in ./out.csv",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "334: export the table to ./table.csv",
			prompt:            "Export the table to ./table.csv",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "334: create config.yaml. Do not modify main.go.",
			prompt:            "Create ./config.yaml. Do not modify ./main.go.",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "334: write a function to save a file (no write)",
			prompt:            "Write a function to save a file",
			wantWriteRequired: false,
			wantWriteTool:     true,
		},
		{
			name:              "334: write a function that takes a path to a file (no write)",
			prompt:            "Write a function that takes a path to a file",
			wantWriteRequired: false,
			wantWriteTool:     true,
		},
		// #340 table 1 (multi-step and/comma + make + filename in object)
		{
			name:              "340: read a.txt and write summary to b.txt",
			prompt:            "Read ./a.txt and write the summary to ./b.txt",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "340: read a.txt, summarize it and save it to b.txt",
			prompt:            "Read ./a.txt, summarize it and save it to ./b.txt",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "340: analyze sales.csv and create a report",
			prompt:            "Analyze ./sales.csv and create a report",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "340: research electric cars and write a report",
			prompt:            "Research electric cars and write a report",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "340: produce a detailed dossier and write it to obsidian vault",
			prompt:            "Produce a detailed dossier of me and write it to my Obsidian vault",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "340: without asking questions, create setup.sh",
			prompt:            "Without asking questions, create ./setup.sh",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "340: make a file with my shopping list",
			prompt:            "Make a file with my shopping list",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "340: create a report.md summarizing the logs",
			prompt:            "Create a report.md summarizing the logs",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		// #340 table 2 (comma before write, don't forget to, put simply)
		{
			name:              "340: never mind the tests, write main.go",
			prompt:            "Never mind the tests, write ./main.go",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "340: do not explain anything, just write main.go",
			prompt:            "Do not explain anything, just write ./main.go",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "340: don't forget to save result to out.txt",
			prompt:            "Don't forget to save the result to ./out.txt",
			wantWriteRequired: true,
			wantWriteTool:     true,
		},
		{
			name:              "340: put simply, what is a file (no write)",
			prompt:            "Put simply, what is a file?",
			wantWriteRequired: false,
			wantWriteTool:     true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			syn := tasksynth.SynthesizeTaskState(tc.prompt, 1, nil)
			percept := perception.BuildPerception(tc.prompt, syn)
			pol := DeriveTurnEnvelopePolicyClassified(tc.prompt, syn, percept, 1, classify.TurnClassification{}, core.TurnEnvelopesConfig{})

			if pol.RequireArtifactWrite != tc.wantWriteRequired {
				t.Errorf("RequireArtifactWrite = %v, want %v (profile=%q reason=%s)", pol.RequireArtifactWrite, tc.wantWriteRequired, pol.ToolProfile, pol.Reason)
			}
			if got := ToolAllowedForPolicy("write_file", pol); got != tc.wantWriteTool {
				t.Errorf("ToolAllowedForPolicy(write_file) = %v, want %v (profile=%q)", got, tc.wantWriteTool, pol.ToolProfile)
			}
		})
	}
}
