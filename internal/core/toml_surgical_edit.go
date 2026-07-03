package core

import (
	"fmt"
	"strings"
)

// toml_surgical_edit.go — comment-preserving, in-place TOML value edits.
//
// The config and security repairers heal a SMALL, FIXED set of keys. Rewriting
// the whole file via MarshalTOML struct-serializes the Config and DROPS the
// operator's hand-authored comments + field ordering. The operator accepted the
// auto-rewrite but wants their comments preserved, so the apply paths instead
// edit ONLY the touched keys here, leaving every other line (comments, ordering,
// whitespace, unrelated keys) byte-identical.
//
// Scope is deliberately narrow — exactly the two operations the mechanic repairs
// perform:
//   - SET a scalar key (string/bool) within its [table] to a new value, keeping
//     any trailing inline comment.
//   - REMOVE blank-string elements from an inline array key within its [table],
//     keeping the other elements + the array's bracket style + inline comment.
//
// These operate on the raw file text. After the apply path runs them it re-parses
// and Validates the result (and restores the .bak if the edit somehow produced
// invalid TOML), so a malformed surgical edit can never be persisted.

// surgicalEditError marks a failure to locate/edit a key surgically, so the
// caller can fall back (or fail loud) rather than silently writing nothing.
type surgicalEditError struct{ msg string }

func (e surgicalEditError) Error() string { return e.msg }

// tableHeader returns the section header line for a (possibly dotted) table
// name, e.g. "security.filesystem" -> "[security.filesystem]". An empty name is
// the document root (no header).
func tableHeader(table string) string {
	if table == "" {
		return ""
	}
	return "[" + table + "]"
}

// findTableRange returns the [start, end) line indices that belong to the given
// table: the lines AFTER its header up to (but not including) the next table
// header (or EOF). For the root table ("") it is the leading lines before the
// first table header. Returns found=false if a named table header is absent.
func findTableRange(lines []string, table string) (start, end int, found bool) {
	header := tableHeader(table)
	if header == "" {
		// Root scope: from line 0 to the first table header.
		for i, ln := range lines {
			if isTableHeader(ln) {
				return 0, i, true
			}
		}
		return 0, len(lines), true
	}
	for i, ln := range lines {
		if strings.TrimSpace(ln) == header {
			start = i + 1
			end = len(lines)
			for j := start; j < len(lines); j++ {
				if isTableHeader(lines[j]) {
					end = j
					break
				}
			}
			return start, end, true
		}
	}
	return 0, 0, false
}

// isTableHeader reports whether a line is a TOML table/array-of-tables header
// ([table] or [[table]]). Trailing inline comments after a header are not
// standard, so a simple bracket-prefix check is sufficient for our files.
func isTableHeader(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "[")
}

// keyLineIndex returns the index of the line within [start,end) that assigns
// key (`key = ...`), or -1. It matches the bare key before "=", ignoring
// leading whitespace, so it does not match a key that merely appears inside a
// value or comment.
func keyLineIndex(lines []string, start, end int, key string) int {
	for i := start; i < end && i < len(lines); i++ {
		if lineAssignsKey(lines[i], key) {
			return i
		}
	}
	return -1
}

// lineAssignsKey reports whether a line is an assignment to key (`key = ...`),
// tolerating surrounding whitespace and optional quoting of the key.
func lineAssignsKey(line, key string) bool {
	t := strings.TrimSpace(line)
	if strings.HasPrefix(t, "#") {
		return false
	}
	eq := strings.Index(t, "=")
	if eq < 0 {
		return false
	}
	lhs := strings.TrimSpace(t[:eq])
	lhs = strings.Trim(lhs, `"'`)
	return lhs == key
}

// splitInlineComment splits a value region into (value, comment) where comment
// includes the leading '#'. It does not split on '#' that sits inside a quoted
// string or array, which is sufficient for the scalar/array shapes the repairers
// touch (the values we set are simple quoted strings/bools/arrays).
func splitInlineComment(s string) (value, comment string) {
	inStr := false
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			if c == quote {
				inStr = false
			}
			continue
		}
		switch c {
		case '"', '\'':
			inStr = true
			quote = c
		case '#':
			return s[:i], s[i:]
		}
	}
	return s, ""
}

// setScalarValue rewrites the RHS of `key = <val>` within table to newRHS,
// preserving the line's leading indentation, the key text, and any trailing
// inline comment. newRHS must be the fully-rendered value token (e.g. `"Peer"`
// or `true`). It returns the edited line set or a surgicalEditError if the key
// is not present in the table.
func setScalarValue(lines []string, table, key, newRHS string) ([]string, error) {
	start, end, found := findTableRange(lines, table)
	if !found {
		return nil, surgicalEditError{fmt.Sprintf("surgical set: table %q not found", table)}
	}
	idx := keyLineIndex(lines, start, end, key)
	if idx < 0 {
		return nil, surgicalEditError{fmt.Sprintf("surgical set: key %q not found in table %q", key, table)}
	}

	line := lines[idx]
	eq := strings.Index(line, "=")
	if eq < 0 {
		return nil, surgicalEditError{fmt.Sprintf("surgical set: malformed assignment for %q", key)}
	}
	lhs := line[:eq+1] // includes the '='
	rhs := line[eq+1:]

	// Preserve the single space the writers use after '=' if the original had one.
	leadSpace := ""
	if strings.HasPrefix(rhs, " ") {
		leadSpace = " "
	}
	_, comment := splitInlineComment(strings.TrimLeft(rhs, " "))
	rebuilt := lhs + leadSpace + newRHS
	if comment != "" {
		rebuilt += " " + comment
	}

	out := append([]string(nil), lines...)
	out[idx] = rebuilt
	return out, nil
}

// setOrInsertScalarValue sets key=newRHS in table, INSERTING the key (and the table
// header, if absent) when the assignment does not yet exist. Unlike setScalarValue —
// which edits an existing assignment and errors if it is missing — this writes a config
// field the operator left unset, e.g. an AUTO (unset) ctx_size that the autonomic
// memory-pressure repair pins to an explicit lower value. newRHS is the raw right-hand
// side (a bare number or a pre-quoted string). Comments and sibling keys are preserved;
// a key inserted into an existing table goes just under its header, and a newly created
// table is appended after a blank line at EOF.
func setOrInsertScalarValue(lines []string, table, key, newRHS string) ([]string, error) {
	start, end, found := findTableRange(lines, table)
	if found {
		if keyLineIndex(lines, start, end, key) >= 0 {
			return setScalarValue(lines, table, key, newRHS)
		}
		out := make([]string, 0, len(lines)+1)
		out = append(out, lines[:start]...) // start == header index + 1
		out = append(out, key+" = "+newRHS)
		out = append(out, lines[start:]...)
		return out, nil
	}
	out := append([]string(nil), lines...)
	if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
		out = append(out, "")
	}
	out = append(out, tableHeader(table), key+" = "+newRHS)
	return out, nil
}

// removeBlankArrayElements rewrites an inline array assignment `key = [ ... ]`
// within table, dropping only the blank-string elements ("" or "  ") and
// preserving the remaining elements verbatim, the bracket style, and any
// trailing inline comment. It supports the single-line inline-array shape the
// repairers' path lists use. Returns a surgicalEditError if the key/array is
// absent or not an inline array.
func removeBlankArrayElements(lines []string, table, key string) ([]string, error) {
	start, end, found := findTableRange(lines, table)
	if !found {
		return nil, surgicalEditError{fmt.Sprintf("surgical array: table %q not found", table)}
	}
	idx := keyLineIndex(lines, start, end, key)
	if idx < 0 {
		return nil, surgicalEditError{fmt.Sprintf("surgical array: key %q not found in table %q", key, table)}
	}

	line := lines[idx]
	eq := strings.Index(line, "=")
	lhs := line[:eq+1]
	rhs := line[eq+1:]

	leadSpace := ""
	if strings.HasPrefix(rhs, " ") {
		leadSpace = " "
	}
	valuePart, comment := splitInlineComment(strings.TrimLeft(rhs, " "))
	valuePart = strings.TrimSpace(valuePart)

	open := strings.Index(valuePart, "[")
	closeIdx := strings.LastIndex(valuePart, "]")
	if open != 0 || closeIdx < 0 {
		return nil, surgicalEditError{fmt.Sprintf("surgical array: %q is not a single-line inline array", key)}
	}
	inner := valuePart[open+1 : closeIdx]

	kept := keepNonBlankArrayElements(inner)
	rebuiltValue := "[" + strings.Join(kept, ", ") + "]"

	rebuilt := lhs + leadSpace + rebuiltValue
	if comment != "" {
		rebuilt += " " + comment
	}

	out := append([]string(nil), lines...)
	out[idx] = rebuilt
	return out, nil
}

// keepNonBlankArrayElements splits a TOML inline-array body on top-level commas,
// dropping elements whose string value is blank, and returns the surviving
// element tokens verbatim (trimmed of surrounding whitespace, quoting kept).
func keepNonBlankArrayElements(inner string) []string {
	var kept []string
	for _, raw := range splitTopLevelCommas(inner) {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			continue // trailing comma / empty slot, not an element
		}
		if isBlankStringToken(tok) {
			continue
		}
		kept = append(kept, tok)
	}
	return kept
}

// isBlankStringToken reports whether a quoted-string element token is blank
// (empty or whitespace-only inside the quotes), matching dropBlankPathEntries'
// TrimSpace semantics so the surgical edit removes exactly the entries the
// in-memory normalize would.
func isBlankStringToken(tok string) bool {
	if len(tok) >= 2 {
		q := tok[0]
		if (q == '"' || q == '\'') && tok[len(tok)-1] == q {
			return strings.TrimSpace(tok[1:len(tok)-1]) == ""
		}
	}
	return false
}

// splitTopLevelCommas splits on commas that are not inside a quoted string.
func splitTopLevelCommas(s string) []string {
	var parts []string
	var buf strings.Builder
	inStr := false
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			buf.WriteByte(c)
			if c == quote {
				inStr = false
			}
			continue
		}
		switch c {
		case '"', '\'':
			inStr = true
			quote = c
			buf.WriteByte(c)
		case ',':
			parts = append(parts, buf.String())
			buf.Reset()
		default:
			buf.WriteByte(c)
		}
	}
	if buf.Len() > 0 {
		parts = append(parts, buf.String())
	}
	return parts
}

// splitConfigLines splits raw config bytes into lines, remembering whether the
// file ended with a trailing newline so joinConfigLines can round-trip it.
func splitConfigLines(data []byte) (lines []string, trailingNewline bool) {
	s := string(data)
	trailingNewline = strings.HasSuffix(s, "\n")
	if trailingNewline {
		s = strings.TrimSuffix(s, "\n")
	}
	return strings.Split(s, "\n"), trailingNewline
}

// joinConfigLines reassembles lines, restoring the original trailing newline.
func joinConfigLines(lines []string, trailingNewline bool) []byte {
	s := strings.Join(lines, "\n")
	if trailingNewline {
		s += "\n"
	}
	return []byte(s)
}
