package core

import (
	"fmt"
	"os"
	"strings"
)

// unsupportedKeyMarker is appended to a commented-out line so the operator can tell WHY it was
// commented and find every one of them with a single grep. Without it a commented key is
// indistinguishable from one the operator disabled themselves.
// Every marker starts with commentedMarkerPrefix, so one grep finds every line this repair commented.
const (
	commentedMarkerPrefix = "# [roboticus] commented out: "
	unsupportedKeyMarker  = commentedMarkerPrefix + "this version has no such setting"
)

// CommentOutUnsupportedKeys comments out the keys in a config file that the runtime cannot read.
//
// COMMENT OUT, never delete. The key is the operator's INTENT, and intent survives a version where
// the setting does not: a renamed knob is usually meant to be re-set under its new name, and a typo
// is meant to be corrected. Deleting the line throws that away silently; commenting it keeps it
// visible, keeps the file valid, and leaves the operator a one-character undo. KOP-91 (#324) asks for strip as
// an explicitly stronger action, and it is deliberately NOT implemented here: nothing has yet needed
// it, and the reversible form is the one that can be offered by default.
//
// confirmed=false performs NO write and returns what WOULD be commented, which is what makes this
// safe to run from a propose-only pass. Mutating an operator's config is theirs to confirm.
//
// Safety comes from surgicalRewriteConfig rather than from anything invented here: the write is
// serialized and atomic, and the result is re-parsed AND re-validated with an automatic
// restore-from-backup if either fails. So a commenting bug cannot leave the operator with a config
// that does not load -- which matters more here than usual, since the whole point is that these lines
// were never read in the first place.
func CommentOutUnsupportedKeys(path string, confirmed bool) (keys []UnsupportedKey, backupPath string, err error) {
	path = selectedConfigPath(path)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("read config %s: %w", path, err)
	}
	keys, err = ClassifyUnsupportedKeys(raw)
	if err != nil || len(keys) == 0 || !confirmed {
		return keys, "", err
	}

	backupPath, err = BackupConfigFile(path, configRepairBackupMaxCount, configRepairBackupMaxAgeDays)
	if err != nil {
		return nil, "", fmt.Errorf("backup config before commenting unsupported keys: %w", err)
	}

	edit := func(lines []string) ([]string, error) {
		for _, u := range keys {
			if u.Effect == EffectCarried {
				// Write the replacement FIRST: commenting the old line alone would drop a value
				// the loader still applies.
				dot := strings.LastIndex(u.Replacement, ".")
				var err error
				if lines, err = setOrInsertScalarValue(lines, u.Replacement[:dot], u.Replacement[dot+1:], u.CarriedRHS); err != nil {
					return nil, fmt.Errorf("migrate %s to %s: %w", u.Key, u.Replacement, err)
				}
			}
			out, ok := commentOutKeyLine(lines, u.Key, u.Marker())
			if !ok {
				// A key the detector reported but the line editor cannot locate is NOT silently
				// skipped: it means the two disagree about the file, and continuing would report
				// work that did not happen.
				return nil, fmt.Errorf("no assignment line found for unsupported key %q", u.Key)
			}
			lines = out
		}
		return lines, nil
	}

	if err := surgicalRewriteConfig(path, backupPath, edit); err != nil {
		return nil, backupPath, err
	}
	return keys, backupPath, nil
}

// commentOutKeyLine comments out the assignment for a dotted key, returning ok=false if it cannot be
// located.
//
// A nested key is looked up under the longest existing table header that assigns the rest of the
// path (see keyTableRange). A single-segment path is a top-level key, handled by scanning ahead of
// the first table header.
//
// An already-commented line is left alone and reported as located, so re-running is idempotent rather
// than producing `## key` and a second marker.
func commentOutKeyLine(lines []string, dotted, marker string) ([]string, bool) {
	// A whole unknown TABLE reports as its table name with no assignment line.
	if out, ok := commentOutTable(lines, dotted, marker); ok {
		return out, true
	}
	_, _, nested := strings.Cut(dotted, ".")
	start, end, key := 0, len(lines), dotted
	if nested {
		var found bool
		if start, end, key, found = keyTableRange(lines, dotted); !found {
			return lines, false
		}
	} else {
		// A top-level key sits before the first table header.
		for i, line := range lines {
			if isTableHeader(line) {
				end = i
				break
			}
		}
	}

	idx := keyLineIndex(lines, start, end, key)
	if idx < 0 {
		return lines, false
	}

	if strings.HasPrefix(strings.TrimSpace(lines[idx]), "#") {
		return lines, true // already commented; idempotent
	}
	out := append([]string(nil), lines...)
	out[idx] = "# " + out[idx] + "  " + marker
	return out, true
}

// keyTableRange finds the table that holds a dotted key: the LONGEST header prefix that exists and
// assigns the rest of the path. A key in a sub-table ([providers.anthropic] + cost_per_input_token)
// and a dotted key in a parent table ([models] + local_chat_host.gpu_layers) both resolve.
func keyTableRange(lines []string, dotted string) (start, end int, key string, found bool) {
	parts := strings.Split(dotted, ".")
	for i := len(parts) - 1; i >= 1; i-- {
		table, rest := strings.Join(parts[:i], "."), strings.Join(parts[i:], ".")
		if s, e, ok := findTableRange(lines, table); ok && keyLineIndex(lines, s, e, rest) >= 0 {
			return s, e, rest, true
		}
	}
	return 0, 0, "", false
}

// commentOutTable comments out an unknown table: its header, every line of its body, and every
// sub-table under it ([t.x], [[t]], [[t.x]]). It returns ok=false if no such header exists.
//
// The BODY is commented too, never the header alone. A key below a commented header belongs to the
// table above it, so a header-only edit moves `enabled = true` from an inert [revenue] into whatever
// table precedes it and switches that feature on. The result still parses and validates, so the
// re-check after the write cannot catch it. The header carries the marker; body lines get a plain
// "# " so the operator's values read as they were.
func commentOutTable(lines []string, table, marker string) ([]string, bool) {
	var out []string
	inside, alreadyDone := false, false
	for i, line := range lines {
		if commentedTableName(line) == table {
			// Commented by this repair already, directly or as a sub-table of a parent commented
			// earlier in the same pass (an empty [t] above [t.x] reports both): located, nothing to do.
			alreadyDone = true
			continue
		}
		if isTableHeader(line) {
			name := tableHeaderName(line)
			inside = name == table || strings.HasPrefix(name, table+".")
			if inside {
				if out == nil {
					out = append([]string(nil), lines...)
				}
				out[i] = "# " + line + "  " + marker
			}
			continue
		}
		t := strings.TrimSpace(line)
		if inside && t != "" && !strings.HasPrefix(t, "#") {
			out[i] = "# " + line
		}
	}
	if out == nil {
		return lines, alreadyDone
	}
	return out, true
}

// commentedTableName returns the table name of a header this repair commented out (it carries the
// marker), or "".
func commentedTableName(line string) string {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, "#") || !strings.Contains(t, commentedMarkerPrefix) {
		return ""
	}
	t = strings.TrimSpace(strings.TrimPrefix(t, "#"))
	if !isTableHeader(t) {
		return ""
	}
	return tableHeaderName(t)
}

// tableHeaderName returns the dotted name in a [table] or [[array.table]] header, ignoring spacing
// and a trailing comment.
func tableHeaderName(line string) string {
	t := strings.TrimSpace(line)
	open, closing := "[", "]"
	if strings.HasPrefix(t, "[[") {
		open, closing = "[[", "]]"
	}
	t = strings.TrimPrefix(t, open)
	if i := strings.Index(t, closing); i >= 0 {
		t = t[:i]
	}
	parts := strings.Split(t, ".")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return strings.Join(parts, ".")
}
