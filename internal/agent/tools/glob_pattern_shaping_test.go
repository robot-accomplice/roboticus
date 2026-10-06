package tools

import (
	"strings"
	"testing"
)

// RECORDED (long_mixed_topic_continuity, "list files whose names contain roadmap"). The tool text
// said only "use actual filename extensions (for example **/*.md)", and the bundled 3B copied it:
// across recorded runs the step searched **/*.md 18 times, **/*.roadmap 5 times and **/*roadmap*
// twice. Replay of the exact request (suite at 19fcf9cb, turn 1ddda9ea) on the bundled model: as
// shipped 0/10 searched by name; with a name-part example in the tool text 10/10. The extension
// guidance stays (it is why "markdown files" become **/*.md, not **/*.markdown); the name-part
// example must stay beside it.
func TestGlobFiles_TextTeachesBothExtensionAndNamePart(t *testing.T) {
	g := &GlobFilesTool{}
	for label, text := range map[string]string{"description": g.Description(), "pattern schema": string(g.ParameterSchema())} {
		if !strings.Contains(text, "**/*.md") {
			t.Errorf("%s lost the extension example: %s", label, text)
		}
		if !strings.Contains(text, "**/*roadmap*") {
			t.Errorf("%s lacks the name-part example: %s", label, text)
		}
	}
}
