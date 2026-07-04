package cmdutil

import (
	"bytes"
	"strings"
	"testing"
)

func TestConfirm(t *testing.T) {
	cases := []struct {
		name       string
		input      string
		defaultYes bool
		want       bool
		wantSuffix string
	}{
		{"explicit yes, default no", "y\n", false, true, "[y/N]"},
		{"explicit no, default no", "n\n", false, false, "[y/N]"},
		{"empty takes default no", "\n", false, false, "[y/N]"},
		{"empty takes default yes", "\n", true, true, "[Y/n]"},
		{"explicit no overrides default yes", "n\n", true, false, "[Y/n]"},
		{"yes word", "yes\n", false, true, "[y/N]"},
		{"whitespace + uppercase Y", "  Y  \n", false, true, "[y/N]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			got := Confirm(strings.NewReader(tc.input), &out, "Proceed?", tc.defaultYes)
			if got != tc.want {
				t.Errorf("Confirm(%q, defaultYes=%v) = %v, want %v", tc.input, tc.defaultYes, got, tc.want)
			}
			rendered := out.String()
			// Design-language: a blank line + 2-space indent before the question, the
			// correct default suffix, and a trailing blank-line separator after the read.
			if !strings.HasPrefix(rendered, "\n  Proceed? "+tc.wantSuffix+" ") {
				t.Errorf("prompt not in design-language style; got %q", rendered)
			}
			if !strings.HasSuffix(rendered, "\n") {
				t.Errorf("Confirm must print a trailing newline separator; got %q", rendered)
			}
		})
	}
}
