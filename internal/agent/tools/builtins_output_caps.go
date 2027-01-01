package tools

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"roboticus/internal/core"
)

// effectiveListDirectoryMaxEntries resolves the entry cap for list_directory.
// 0 uses core.DefaultListDirectoryMaxEntries; negative disables the cap.
func effectiveListDirectoryMaxEntries(configured int) int {
	if configured < 0 {
		return 0
	}
	if configured == 0 {
		return core.DefaultListDirectoryMaxEntries
	}
	return configured
}

// effectiveReadFileMaxBytes resolves the default byte cap for unpaginated read_file.
// 0 uses core.DefaultReadFileMaxBytes; negative disables the cap.
func effectiveReadFileMaxBytes(configured int) int {
	if configured < 0 {
		return 0
	}
	if configured == 0 {
		return core.DefaultReadFileMaxBytes
	}
	return configured
}

// paginateReadFileOutput applies optional 1-based line offset/limit or the default
// byte ceiling, appending a pagination hint when content is truncated.
func paginateReadFileOutput(content string, offsetLine, maxLines, maxBytes int) string {
	if offsetLine > 0 || maxLines > 0 {
		lines := strings.Split(content, "\n")
		total := len(lines)
		start := 0
		if offsetLine > 1 {
			start = offsetLine - 1
		}
		if start >= total {
			return fmt.Sprintf("[offset %d is beyond end of file (%d lines)]", offsetLine, total)
		}
		end := total
		if maxLines > 0 && start+maxLines < end {
			end = start + maxLines
		}
		out := strings.Join(lines[start:end], "\n")
		if end < total {
			out += fmt.Sprintf("\n[showing lines %d-%d of %d; pass offset=%d to read more]", start+1, end, total, end+1)
		}
		return out
	}

	if maxBytes <= 0 || len(content) <= maxBytes {
		return content
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(content[cut]) {
		cut--
	}
	shownLines := strings.Count(content[:cut], "\n") + 1
	totalLines := strings.Count(content, "\n") + 1
	return content[:cut] + fmt.Sprintf("\n[truncated at %d of %d bytes (~line %d of %d); pass offset=%d and limit to read more]",
		cut, len(content), shownLines, totalLines, shownLines+1)
}
