package tools

import (
	"strings"
	"testing"
)

// The bash sandbox lets a command write only in the workspace and its private TMPDIR. The tool
// description did not say so. On 2026-12-05 (turn 5eb5278d) the model wrote to /tmp four times,
// got "Operation not permitted" each time, and found the workspace only by trial. The description
// is the one place the model learns this before its first call.
func TestBashDescriptionSaysWhereACommandCanWrite(t *testing.T) {
	desc := (&BashTool{}).Description()
	for _, want := range []string{"$TMPDIR", "/tmp"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("the bash description does not mention %s: %q", want, desc)
		}
	}
}
