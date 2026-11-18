// Code organization: part of package pipeline, split from guards_truthfulness.go (~500-line cap).
package pipeline

import (
	agenttools "kopos/internal/agent/tools"
	"strings"
)

func missingArtifactWriteContentPhrases(results []ToolResultEntry, prompt string) []string {
	phrases := ExpectedArtifactContentPhrases(prompt)
	if len(phrases) == 0 {
		return nil
	}
	var writtenContent []string
	for _, tr := range results {
		if !agenttools.WritesPersistentArtifact(tr.ToolName) || toolResultSignalsFailure(tr) || tr.ArtifactProof == nil {
			continue
		}
		content := strings.TrimSpace(tr.ArtifactProof.Content)
		if content == "" {
			content = strings.TrimSpace(tr.ArtifactProof.ContentPreview)
		}
		if content != "" {
			writtenContent = append(writtenContent, content)
		}
	}
	if len(writtenContent) == 0 {
		return nil
	}
	joined := strings.ToLower(strings.Join(writtenContent, "\n"))
	var missing []string
	for _, phrase := range phrases {
		if !strings.Contains(joined, strings.ToLower(phrase)) {
			missing = append(missing, phrase)
		}
	}
	return missing
}
