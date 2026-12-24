package turntext

import (
	"slices"
	"testing"
)

func TestLooksLikeFocusedInspectionTurn_ReturnToTopicUsesPriorToolFactsIsSynthesis(t *testing.T) {
	content := "Return to the original topic. What did we narrow the Kopos technical-debt discussion down to, what docs/filesystem tool-backed facts interrupted us, and how should those facts affect the recommendation?"
	if LooksLikeFocusedInspectionTurn(content, true) {
		t.Fatal("return-to-topic synthesis over prior tool-backed facts should not become a fresh inspection turn")
	}
}

func TestForbiddenWritePaths_348(t *testing.T) {
	cases := []struct {
		prompt    string
		wantPaths []string
		wantNot   []string
	}{
		{
			prompt:    "Please do not change ./main.go",
			wantPaths: []string{"./main.go"},
		},
		{
			prompt:    "Can you check ./main.go? Please do not modify it.",
			wantPaths: []string{"./main.go"},
		},
		{
			prompt:    "Review ./main.go without making any changes.",
			wantPaths: []string{"./main.go"},
		},
		{
			prompt:    "Leave ./main.go untouched and tell me what it does.",
			wantPaths: []string{"./main.go"},
		},
		{
			prompt:    "Do not touch ./a.txt, create ./b.txt instead.",
			wantPaths: []string{"./a.txt"},
			wantNot:   []string{"./b.txt"},
		},
		{
			prompt:    "Can you read ./a.txt and write the summary to ./b.txt?",
			wantPaths: nil,
		},
		// #351 section 1 table: must NOT forbid the file the user asks to change.
		{
			prompt:    "Without changing ./util.go, fix ./main.go",
			wantPaths: []string{"./util.go"},
			wantNot:   []string{"./main.go"},
		},
		{
			prompt:    "Do not explain, write ./main.go",
			wantPaths: nil,
		},
		{
			prompt:    "Don't overthink it, create ./main.go",
			wantPaths: nil,
		},
		{
			prompt:    "Do not ask me questions and just write ./main.go",
			wantPaths: nil,
		},
		{
			prompt:    "Don't just describe it, write ./main.go",
			wantPaths: nil,
		},
		{
			prompt:    "Update ./main.go. Do not change anything except ./main.go",
			wantPaths: nil,
		},
		{
			prompt:    "Do not change any file except ./main.go. Fix the bug in it.",
			wantPaths: nil,
		},
		{
			prompt:    "Do not leave ./main.go broken. Fix it.",
			wantPaths: nil,
		},
		{
			prompt:    "Update ./main.go. Do not remove the comments in ./main.go.",
			wantPaths: nil,
		},
		// #351 protection list: must remain protected.
		{
			prompt:    "Please do not change, edit, or delete ./main.go",
			wantPaths: []string{"./main.go"},
		},
		{
			prompt:    "Explain ./main.go. Don't modify the file.",
			wantPaths: []string{"./main.go"},
		},
		{
			prompt:    "Read ./main.go. Leave it untouched.",
			wantPaths: []string{"./main.go"},
		},
		{
			prompt:    "Do not touch ./a.txt, create ./b.txt instead",
			wantPaths: []string{"./a.txt"},
			wantNot:   []string{"./b.txt"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.prompt, func(t *testing.T) {
			got := ForbiddenWritePaths(tc.prompt)
			for _, want := range tc.wantPaths {
				if !slices.Contains(got, want) {
					t.Errorf("ForbiddenWritePaths(%q) = %v, want %q included", tc.prompt, got, want)
				}
			}
			for _, unwanted := range tc.wantNot {
				if slices.Contains(got, unwanted) {
					t.Errorf("ForbiddenWritePaths(%q) = %v, must not include %q", tc.prompt, got, unwanted)
				}
			}
			if len(tc.wantPaths) == 0 && len(got) != 0 {
				t.Errorf("ForbiddenWritePaths(%q) = %v, want empty", tc.prompt, got)
			}
		})
	}
}
