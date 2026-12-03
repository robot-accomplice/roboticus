package turntext

import "strings"

func HasExplicitWebURL(content string) bool {
	normalized := strings.ToLower(stripMediaReferenceProjectionLines(content))
	return strings.Contains(normalized, "http://") || strings.Contains(normalized, "https://") || strings.Contains(normalized, "www.")
}

func stripMediaReferenceProjectionLines(content string) string {
	var kept []string
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.ToLower(strings.TrimSpace(line))
		if strings.HasPrefix(trimmed, "[image url:") ||
			strings.HasPrefix(trimmed, "[image:") ||
			strings.HasPrefix(trimmed, "[audio:") ||
			strings.HasPrefix(trimmed, "[camera frame:") ||
			strings.HasPrefix(trimmed, "[file:") ||
			strings.HasPrefix(trimmed, "[media:") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}
