// Code organization: part of package pipeline, split from guards_truthfulness.go (~500-line cap).
package pipeline

import (
	"path/filepath"
	"regexp"
	agenttools "roboticus/internal/agent/tools"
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

func inspectionListingCoverageRequired(prompt string) bool {
	lower := strings.ToLower(prompt)
	if inspectionAggregatePrompt(lower) && !inspectionEntryListingPrompt(lower) {
		return false
	}
	// "inspect" and "tell me" are inspection/delivery verbs: a turn like "Inspect my
	// vault directory and tell me what files are in it" gathers a real listing, so the
	// answer must DELIVER the observed entries — not rephrase the question (RCA:
	// adversarial ADV-VAULT-EVIDENCE-DELIVERY; coverage-0 is not satisfiable by
	// restating). Scoped by the directory/folder/vault/files target requirement below.
	actionMarkers := []string{"list", "report", "summarize", "summary", "top-level", "entries", "contents", "what is there", "what's there", "inspect", "tell me"}
	targetMarkers := []string{"directory", "folder", "path", "vault", "files", "filenames", "filename", "file names", "entries", "contents"}
	return containsAnyMarker(lower, actionMarkers) && containsAnyMarker(lower, targetMarkers)
}

func inspectionAggregatePrompt(lowerPrompt string) bool {
	return containsAnyMarker(lowerPrompt, []string{
		"count", "how many", "number of", "total", "aggregate",
	})
}

func inspectionEntryListingPrompt(lowerPrompt string) bool {
	return containsAnyMarker(lowerPrompt, []string{
		"list", "entries", "contents", "names", "filenames", "file names",
		"filename", "top-level", "top level", "show me", "what is there", "what's there",
	})
}

func inspectionEvidenceEntries(results []ToolResultEntry) []string {
	entries := make([]string, 0, 8)
	for _, tr := range results {
		if !inspectionToolProvidesListing(tr.ToolName) || toolResultSignalsFailure(tr) {
			continue
		}
		for _, line := range strings.Split(tr.Output, "\n") {
			entry := normalizeInspectionEntry(line)
			if entry == "" {
				continue
			}
			entries = append(entries, entry)
			if len(entries) >= 12 {
				return entries
			}
		}
	}
	return entries
}

func inspectionToolProvidesListing(toolName string) bool {
	name := strings.ToLower(toolName)
	return strings.Contains(name, "glob") ||
		strings.Contains(name, "list") ||
		strings.Contains(name, "search") ||
		strings.Contains(name, "inventory") ||
		strings.Contains(name, "inspect")
}

func normalizeInspectionEntry(line string) string {
	entry := strings.TrimSpace(line)
	entry = strings.TrimPrefix(entry, "- ")
	entry = strings.TrimPrefix(entry, "* ")
	entry = strings.Trim(entry, "`'\" ")
	entry = stripInspectionEntryAdornment(entry)
	if entry == "" || strings.HasPrefix(entry, "{") || strings.HasPrefix(entry, "[") {
		return ""
	}
	lower := strings.ToLower(entry)
	if strings.HasPrefix(lower, "matched ") && strings.Contains(lower, " showing first ") {
		return ""
	}
	entry = strings.TrimRight(entry, "/")
	base := filepath.Base(entry)
	if base == "." || base == string(filepath.Separator) {
		return ""
	}
	return base
}

var inspectionEntryAdornmentRE = regexp.MustCompile(`\s+\((?:\d+(?:\.\d+)?\s*)?(?:bytes?|kb|mb|gb|items?|entries?)\)\s*$`)

func stripInspectionEntryAdornment(entry string) string {
	return strings.TrimSpace(inspectionEntryAdornmentRE.ReplaceAllString(entry, ""))
}

func contentMentionsObservedInspectionEntry(content string, entries []string) bool {
	lower := strings.ToLower(content)
	for _, entry := range entries {
		if len(entry) < 3 {
			continue
		}
		if strings.Contains(lower, strings.ToLower(entry)) {
			return true
		}
	}
	return false
}
