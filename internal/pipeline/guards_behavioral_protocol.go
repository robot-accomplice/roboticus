// Code organization: part of package pipeline, split from guards_behavioral.go (~500-line cap).
package pipeline

import (
	"strings"
)

func stripFencedCodeBlocks(content string) string {
	lines := strings.Split(content, "\n")
	var kept []string
	inFence := false
	fenceMarker := ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inFence {
			if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
				inFence = true
				fenceMarker = trimmed[:3]
				continue
			}
			kept = append(kept, line)
			continue
		}
		if strings.HasPrefix(trimmed, fenceMarker) {
			inFence = false
			fenceMarker = ""
		}
	}
	return strings.Join(kept, "\n")
}
