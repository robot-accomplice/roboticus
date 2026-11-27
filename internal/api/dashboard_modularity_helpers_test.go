// Code organization: test file split by responsibility (~500-line cap).
package api

import (
	"strings"
	"testing"
)

// dashboardSource returns the assembled dashboard page, the bytes the handler serves.
func dashboardSource(t *testing.T) string {
	t.Helper()
	return dashboardHTML
}

func extractQuotedStrings(s string) []string {
	var result []string
	for {
		start := strings.Index(s, "'")
		if start < 0 {
			break
		}
		end := strings.Index(s[start+1:], "'")
		if end < 0 {
			break
		}
		result = append(result, s[start+1:start+1+end])
		s = s[start+1+end+1:]
	}
	return result
}

func extractDelimitedBlock(t *testing.T, content, marker string) string {
	t.Helper()
	start := strings.Index(content, marker)
	if start < 0 {
		t.Fatalf("marker %q not found", marker)
	}
	open := strings.Index(content[start:], "{")
	if open < 0 {
		t.Fatalf("marker %q has no opening brace", marker)
	}
	i := start + open
	depth := 0
	for ; i < len(content); i++ {
		switch content[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return content[start : i+1]
			}
		}
	}
	t.Fatalf("marker %q block is not closed", marker)
	return ""
}
