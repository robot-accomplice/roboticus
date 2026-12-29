package channel

import (
	"strings"
	"testing"
)

// Telegram MarkdownV2 treats '\' as an escape prefix in both plain text and
// code entities. Unescaped backslashes in Windows paths (C:\code\roboticus,
// C:\Users\operator\.roboticus\workspace) were silently stripped by Telegram into
// "C:coderoboticus" and "C:Usersoperator.roboticusworkspace" (#453).
func TestTelegramFormatter_WindowsPathsPreserveBackslashes(t *testing.T) {
	f := &TelegramFormatter{}

	cases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "plain text Windows path",
			input: `I cannot access C:\code\roboticus because it is outside allowed paths.`,
			want:  `I cannot access C:\\code\\roboticus because it is outside allowed paths\.`,
		},
		{
			name:  "parenthesized Windows path with dotfile",
			input: `clone into my workspace (C:\Users\operator\.roboticus\workspace).`,
			want:  `clone into my workspace \(C:\\Users\\operator\\\.roboticus\\workspace\)\.`,
		},
		{
			name:  "inline code Windows path",
			input: "Check `C:\\code\\roboticus` and `C:\\Users\\operator\\.roboticus\\workspace`.",
			want:  "Check `C:\\\\code\\\\roboticus` and `C:\\\\Users\\\\operator\\\\.roboticus\\\\workspace`\\.",
		},
		{
			name:  "inline code ending with trailing backslash",
			input: "Root is `C:\\` today.",
			want:  "Root is `C:\\\\` today\\.",
		},
		{
			name:  "bold Windows path",
			input: `**C:\code\roboticus**`,
			want:  `*C:\\code\\roboticus*`,
		},
		{
			name:  "header Windows path",
			input: `# C:\code\roboticus`,
			want:  `*C:\\code\\roboticus*`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := f.Format(tc.input)
			if got != tc.want {
				t.Errorf("Format(%q)\n got: %q\nwant: %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestTelegramFormatter_CodeBlockWindowsPathPreservesBackslashes(t *testing.T) {
	f := &TelegramFormatter{}
	in := "```\nC:\\Users\\operator\\.roboticus\\workspace\n```"
	got := f.Format(in)
	want := "```\nC:\\\\Users\\\\operator\\\\.roboticus\\\\workspace\n```"
	if got != want {
		t.Errorf("Format(%q)\n got: %q\nwant: %q", in, got, want)
	}
	if !strings.Contains(got, `C:\\Users\\operator\\.roboticus\\workspace`) {
		t.Errorf("expected double-escaped backslashes inside code block, got %q", got)
	}
}
