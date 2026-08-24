package core

import (
	"fmt"
	"os"
	"strings"
)

// unsupportedKeyMarker is appended to a commented-out line so the operator can tell WHY it was
// commented and find every one of them with a single grep. Without it a commented key is
// indistinguishable from one the operator disabled themselves.
const unsupportedKeyMarker = "# [kopos] commented out: this version has no such setting"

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
func CommentOutUnsupportedKeys(path string, confirmed bool) (commented []string, backupPath string, err error) {
	path = selectedConfigPath(path)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("read config %s: %w", path, err)
	}
	keys, err := UnsupportedConfigKeys(raw)
	if err != nil {
		return nil, "", err
	}
	if len(keys) == 0 {
		return nil, "", nil
	}
	if !confirmed {
		return keys, "", nil
	}

	backupPath, err = BackupConfigFile(path, configRepairBackupMaxCount, configRepairBackupMaxAgeDays)
	if err != nil {
		return nil, "", fmt.Errorf("backup config before commenting unsupported keys: %w", err)
	}

	var done []string
	edit := func(lines []string) ([]string, error) {
		for _, key := range keys {
			out, ok := commentOutKeyLine(lines, key)
			if !ok {
				// A key the detector reported but the line editor cannot locate is NOT silently
				// skipped: it means the two disagree about the file, and continuing would report
				// work that did not happen.
				return nil, fmt.Errorf("no assignment line found for unsupported key %q", key)
			}
			lines = out
			done = append(done, key)
		}
		return lines, nil
	}

	if err := surgicalRewriteConfig(path, backupPath, edit); err != nil {
		return nil, backupPath, err
	}
	return done, backupPath, nil
}

// commentOutKeyLine comments out the assignment for a dotted key, returning ok=false if it cannot be
// located.
//
// The section is the FIRST path segment and the key is the remainder, matching how the file is
// actually written: a nested value lives as `local_chat_host.gpu_layers` under `[models]`, not under a
// `[models.local_chat_host]` header. A single-segment path is a top-level key, handled by scanning
// ahead of the first table header.
//
// An already-commented line is left alone and reported as located, so re-running is idempotent rather
// than producing `## key` and a second marker.
func commentOutKeyLine(lines []string, dotted string) ([]string, bool) {
	section, key, nested := strings.Cut(dotted, ".")
	start, end := 0, len(lines)
	if nested {
		var found bool
		if start, end, found = findTableRange(lines, section); !found {
			return lines, false
		}
	} else {
		key = dotted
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
		// A whole unknown TABLE reports as a bare section name with no assignment line; comment its
		// header so the operator sees which block is inert.
		if !nested {
			if h := tableHeaderIndex(lines, dotted); h >= 0 {
				out := append([]string(nil), lines...)
				out[h] = "# " + out[h] + "  " + unsupportedKeyMarker
				return out, true
			}
		}
		return lines, false
	}

	if strings.HasPrefix(strings.TrimSpace(lines[idx]), "#") {
		return lines, true // already commented; idempotent
	}
	out := append([]string(nil), lines...)
	out[idx] = "# " + out[idx] + "  " + unsupportedKeyMarker
	return out, true
}

// tableHeaderIndex returns the line index of a table header, or -1.
func tableHeaderIndex(lines []string, table string) int {
	want := tableHeader(table)
	for i, line := range lines {
		if strings.TrimSpace(line) == want {
			return i
		}
	}
	return -1
}
