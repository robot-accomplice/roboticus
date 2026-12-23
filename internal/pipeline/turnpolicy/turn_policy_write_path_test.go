package turnpolicy

import (
	"testing"

	"kopos/internal/core"
	"kopos/internal/pipeline/classify"
	"kopos/internal/pipeline/perception"
	"kopos/internal/pipeline/tasksynth"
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
			name:              "read-only inspection of readme stays focused_inspection",
			prompt:            "Show me the contents of ./README.md.",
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
