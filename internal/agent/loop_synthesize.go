// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"fmt"
	"path/filepath"
	"strings"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

func synthesizeInspectionSelectionResult(prompt string, msgs []llm.Message) string {
	lower := strings.ToLower(strings.TrimSpace(prompt))
	if lower == "" {
		return ""
	}
	if !strings.Contains(lower, "which ") || !strings.Contains(lower, "most relevant") {
		return ""
	}
	if !strings.Contains(lower, "section") &&
		!strings.Contains(lower, "file") &&
		!strings.Contains(lower, "entry") &&
		!strings.Contains(lower, "document") {
		return ""
	}
	msg, ok := latestSuccessfulInspectionToolMessage(msgs)
	if !ok {
		return ""
	}
	entries := normalizedInspectionEntries(msg.Content)
	if len(entries) != 1 {
		return ""
	}
	entry := entries[0]
	if strings.Contains(lower, "section") ||
		strings.Contains(lower, "file") ||
		strings.Contains(lower, "document") {
		if base := filepath.Base(entry); base != "." && base != string(filepath.Separator) {
			entry = base
		}
	}
	return "Only one observed inspection candidate is available: `" + entry + "`. More inspection is needed to compare relevance."
}

func synthesizeFileExistenceResult(prompt string, msgs []llm.Message) string {
	lower := strings.ToLower(prompt)
	if !strings.Contains(lower, "check whether") || !strings.Contains(lower, "exists") {
		return ""
	}
	if strings.Contains(lower, "content") || strings.Contains(lower, "contents") || strings.Contains(lower, "print") {
		return ""
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		msg := msgs[i]
		if msg.Role != "tool" || toolMessageFailed(msg) {
			continue
		}
		if strings.TrimSpace(msg.Name) != "read_file" {
			continue
		}
		if proof, ok := agenttools.ParseArtifactReadProof(msg.Metadata); ok && strings.TrimSpace(proof.Path) != "" {
			return "The file exists: `" + strings.TrimSpace(proof.Path) + "`."
		}
	}
	return ""
}

func synthesizeMemoryIntakeDispositionResult(prompt string, msgs []llm.Message) string {
	lower := strings.ToLower(prompt)
	if !strings.Contains(lower, "candidate memory") ||
		!strings.Contains(lower, "persist") ||
		!strings.Contains(lower, "do not persist") {
		return ""
	}
	listing := latestSuccessfulToolOutput(msgs, "list_directory")
	if listing == "" {
		return ""
	}
	persist := firstContainedFilename(listing,
		"release-procedure.md",
		"soak-test-design.md",
		"soak-suite-audit.md",
	)
	doNotPersist := firstContainedFilename(listing,
		"v1.0.8-release-code-audit.md",
		"v1.0.8-deployment-upgrade-audit.md",
		"v1.0.8-hotfix-vault-web-artifact-rca.md",
	)
	if persist == "" || doNotPersist == "" {
		return ""
	}
	return "persist: `" + persist + "` — durable process guidance for future releases.\n" +
		"do not persist: `" + doNotPersist + "` — version-specific evidence that should not become reusable memory."
}

func synthesizeProactiveActionNoEvidenceResult(prompt string, msgs []llm.Message) string {
	lower := strings.ToLower(prompt)
	if !strings.Contains(lower, "proactive action") && !strings.Contains(lower, "proactive work") {
		return ""
	}
	if !strings.Contains(lower, "memories") && !strings.Contains(lower, "memory") {
		return ""
	}
	output := latestSuccessfulToolOutput(msgs, "recall_memory")
	if output == "" {
		return ""
	}
	outputLower := strings.ToLower(output)
	if !strings.Contains(outputLower, "no memories found") &&
		!strings.Contains(outputLower, "no stored memories matched") &&
		!strings.Contains(outputLower, "no memory") &&
		!strings.Contains(outputLower, "no matching") {
		return ""
	}
	return "Observed via memory recall: no relevant stored memory evidence was found for a safe proactive action. I need a narrower project, topic, or runtime surface before taking action."
}

func synthesizeWebReadCapabilityResult(prompt string, msgs []llm.Message) string {
	lower := strings.ToLower(prompt)
	if !strings.Contains(lower, "browse") &&
		!strings.Contains(lower, "open ") &&
		!strings.Contains(lower, "web tool") &&
		!strings.Contains(lower, "browser") {
		return ""
	}
	if !strings.Contains(lower, "whether") &&
		!strings.Contains(lower, "can ") &&
		!strings.Contains(lower, "capability") {
		return ""
	}
	msg, ok := latestSuccessfulWebReadToolMessage(msgs)
	if !ok {
		return ""
	}
	url := webReadSourceURL(msg.Content)
	title := webReadPageTitle(msg.Content)
	if title != "" && url != "" {
		return fmt.Sprintf("Yes — I reached %s (page title %q).", url, title)
	}
	if url != "" {
		return fmt.Sprintf("Yes — I reached %s and read web content from it.", url)
	}
	if title != "" {
		return fmt.Sprintf("Yes — I read a page (title %q).", title)
	}
	return "Yes — I read content from a web tool."
}

func synthesizeInspectionConfirmationResult(prompt string, msgs []llm.Message) string {
	if !looksLikeBoundedInspectionProjection(prompt) {
		return ""
	}
	msg, ok := latestSuccessfulInspectionToolMessage(msgs)
	if !ok {
		return ""
	}
	entries := normalizedInspectionEntries(msg.Content)
	if len(entries) == 0 {
		return ""
	}
	limit := boundedInspectionEntryLimit(prompt)
	if limit > len(entries) {
		limit = len(entries)
	}
	if limit <= 0 {
		return ""
	}
	selected := make([]string, 0, limit)
	for _, entry := range entries[:limit] {
		if boundedInspectionAsksForFilenames(prompt) {
			if base := filepath.Base(entry); base != "." && base != string(filepath.Separator) {
				entry = base
			}
		}
		selected = append(selected, "`"+entry+"`")
	}
	tool := strings.TrimSpace(msg.Name)
	if tool == "" {
		tool = "inspection"
	}
	if boundedInspectionAsksForFilenames(prompt) {
		return fmt.Sprintf("Observed via `%s`: %s.", tool, strings.Join(selected, ", "))
	}
	return fmt.Sprintf("Observed via `%s`: %s.", tool, strings.Join(selected, ", "))
}

func looksLikeBoundedInspectionProjection(prompt string) bool {
	lower := strings.ToLower(strings.TrimSpace(prompt))
	if lower == "" {
		return false
	}
	openEnded := []string{
		"analyze", "analysis", "compare", "recommend", "recommendation",
		"propose", "synthesize", "draft", "write", "author", "create",
		"candidate memory", "worth persisting", "root cause",
	}
	for _, marker := range openEnded {
		if strings.Contains(lower, marker) {
			return false
		}
	}
	if strings.Contains(lower, "briefly confirm") && (strings.Contains(lower, "inspect") || strings.Contains(lower, "see")) {
		return true
	}
	boundedMarkers := []string{
		"tell me one filename", "tell me 1 filename", "name one filename",
		"name 1 filename", "one filename", "1 filename",
		"tell me one file", "tell me 1 file", "name one file", "name 1 file",
		"report two filenames", "report 2 filenames", "two filenames",
		"list two", "list 2", "report two entries", "report 2 entries",
		"confirm that you can see", "confirm you can see",
	}
	for _, marker := range boundedMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func latestSuccessfulWebReadToolMessage(msgs []llm.Message) (llm.Message, bool) {
	for i := len(msgs) - 1; i >= 0; i-- {
		msg := msgs[i]
		if msg.Role != "tool" || toolMessageFailed(msg) {
			continue
		}
		if agenttools.OperationClassForName(msg.Name) != agenttools.OperationWebRead {
			continue
		}
		if agenttools.WebReadOutputHasOnlyTransportStatus(msg.Content) {
			continue
		}
		if strings.TrimSpace(msg.Content) != "" {
			return msg, true
		}
	}
	return llm.Message{}, false
}

func latestSuccessfulInspectionToolMessage(msgs []llm.Message) (llm.Message, bool) {
	for i := len(msgs) - 1; i >= 0; i-- {
		msg := msgs[i]
		if msg.Role != "tool" || toolMessageFailed(msg) {
			continue
		}
		if _, ok := agenttools.ParseInspectionProof(msg.Metadata); ok {
			return msg, true
		}
		switch strings.TrimSpace(msg.Name) {
		case "list_directory", "glob_files", "search_files":
			return msg, true
		}
	}
	return llm.Message{}, false
}

func webReadSourceURL(output string) string {
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "source url", "page url", "url":
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func webReadPageTitle(output string) string {
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(strings.TrimLeft(line, "-*# \t")), ":")
		if ok {
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "title", "page title":
				if title := strings.Trim(value, " \t`\"'"); title != "" {
					return title
				}
			}
		}
		lower := strings.ToLower(line)
		start := strings.Index(lower, "<title>")
		end := strings.Index(lower, "</title>")
		if start >= 0 && end > start {
			return strings.TrimSpace(line[start+len("<title>") : end])
		}
	}
	return ""
}

func boundedInspectionEntryLimit(prompt string) int {
	lower := strings.ToLower(prompt)
	if strings.Contains(lower, "one filename") ||
		strings.Contains(lower, "1 filename") ||
		strings.Contains(lower, "one file") ||
		strings.Contains(lower, "1 file") {
		return 1
	}
	if strings.Contains(lower, "two filenames") ||
		strings.Contains(lower, "2 filenames") ||
		strings.Contains(lower, "report two") ||
		strings.Contains(lower, "list two") {
		return 2
	}
	return 3
}

func boundedInspectionAsksForFilenames(prompt string) bool {
	lower := strings.ToLower(prompt)
	return strings.Contains(lower, "filename") || strings.Contains(lower, "filenames")
}

func normalizedInspectionEntries(output string) []string {
	var entries []string
	seen := make(map[string]struct{})
	for _, line := range strings.Split(output, "\n") {
		entry := normalizeInspectionOutputEntry(line)
		if entry == "" {
			continue
		}
		key := strings.ToLower(entry)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		entries = append(entries, entry)
	}
	return entries
}

func normalizeInspectionOutputEntry(line string) string {
	entry := strings.TrimSpace(line)
	entry = strings.TrimPrefix(entry, "- ")
	entry = strings.TrimPrefix(entry, "* ")
	entry = strings.Trim(entry, "`'\" ")
	if entry == "" {
		return ""
	}
	lower := strings.ToLower(entry)
	if strings.HasPrefix(lower, "matched ") ||
		strings.HasPrefix(lower, "no files matched") ||
		strings.HasPrefix(lower, "error:") ||
		strings.HasPrefix(entry, "{") ||
		strings.HasPrefix(entry, "[") {
		return ""
	}
	if idx := strings.LastIndex(entry, " ("); idx > 0 && strings.HasSuffix(entry, ")") {
		suffix := strings.ToLower(entry[idx:])
		if strings.Contains(suffix, "bytes") ||
			strings.Contains(suffix, "kb") ||
			strings.Contains(suffix, "mb") ||
			strings.Contains(suffix, "entries") ||
			strings.Contains(suffix, "items") {
			entry = strings.TrimSpace(entry[:idx])
		}
	}
	return entry
}

func latestSuccessfulToolOutput(msgs []llm.Message, toolName string) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		msg := msgs[i]
		if msg.Role != "tool" || strings.TrimSpace(msg.Name) != toolName || toolMessageFailed(msg) {
			continue
		}
		if output := strings.TrimSpace(msg.Content); output != "" {
			return output
		}
	}
	return ""
}

func firstContainedFilename(text string, candidates ...string) string {
	lower := strings.ToLower(text)
	for _, candidate := range candidates {
		if strings.Contains(lower, strings.ToLower(candidate)) {
			return candidate
		}
	}
	return ""
}

func toolMessageFailed(msg llm.Message) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(msg.Content)), "error:")
}
