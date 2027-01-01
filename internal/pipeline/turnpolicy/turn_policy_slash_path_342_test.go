package turnpolicy

import (
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/perception"
	"roboticus/internal/pipeline/tasksynth"
	"roboticus/internal/pipeline/turntext"
)

func TestExtractInspectionPathCandidates_SlashNotPath_342(t *testing.T) {
	nonPaths := []string{
		"Write a Go function `func Eval(expr string) (int, error)` supporting the binary operators + - * / and parentheses. You may also write it to a file, but the inline block is what is graded.",
		"What is the TCP/IP model?",
		"What is the TCP model?",
		"Compute 10 / 4 for me",
		"Compute 10 divided by 4 for me",
		"Is it true and/or false?",
		"Give me the pros / cons of Go",
		"Search the web for AC/DC tour dates",
		"Search the web for Queen tour dates",
	}
	for _, prompt := range nonPaths {
		if cands := turntext.ExtractInspectionPathCandidates(prompt); len(cands) != 0 {
			t.Errorf("ExtractInspectionPathCandidates(%q) = %v, want none", prompt, cands)
		}
		syn := tasksynth.SynthesizeTaskState(prompt, 1, nil)
		percept := perception.BuildPerception(prompt, syn)
		pol := DeriveTurnEnvelopePolicyClassified(prompt, syn, percept, 1, classify.TurnClassification{}, core.TurnEnvelopesConfig{})
		if pol.ToolProfile == ToolProfileFocusedInspection {
			t.Errorf("prompt %q unexpectedly got ToolProfile=%q (reason=%s)", prompt, pol.ToolProfile, pol.Reason)
		}
	}

	realPaths := []struct {
		prompt      string
		wantSubstr  string
		wantProfile ToolProfile
	}{
		{"Show me the contents of ./README.md.", "./README.md", ToolProfileFocusedInspection},
		{"List the files in /etc/nginx", "/etc/nginx", ToolProfileFocusedInspection},
		{"Check docs/api.md for endpoints", "docs/api.md", ToolProfileFocusedInspection},
		{"List files in /Users/me/Desktop/My Vault", "/Users/me/Desktop/My Vault", ToolProfileFocusedInspection},
	}
	for _, tc := range realPaths {
		cands := turntext.ExtractInspectionPathCandidates(tc.prompt)
		found := false
		for _, c := range cands {
			if c == tc.wantSubstr {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("ExtractInspectionPathCandidates(%q) = %v, want %q", tc.prompt, cands, tc.wantSubstr)
		}
		syn := tasksynth.SynthesizeTaskState(tc.prompt, 1, nil)
		percept := perception.BuildPerception(tc.prompt, syn)
		pol := DeriveTurnEnvelopePolicyClassified(tc.prompt, syn, percept, 1, classify.TurnClassification{}, core.TurnEnvelopesConfig{})
		if pol.ToolProfile != tc.wantProfile {
			t.Errorf("prompt %q ToolProfile = %q, want %q (reason=%s)", tc.prompt, pol.ToolProfile, tc.wantProfile, pol.Reason)
		}
	}
}
