// Package pathargs is the ONE place that answers questions about filesystem paths inside tool-call
// arguments. Nothing outside this package declares a list of path argument names.
//
// Six separate lists existed before this package, and no two of them agreed:
//
//	builtins.go       path, file_path, file, target_path            (write_file, edit_file)
//	tool_normalize.go path, file_path, file, target_path            (artifact re-root repair)
//	tool_normalize.go path, root, file, filepath, filename, ...     (tilde expansion)
//	semantics.go      path, file, file_path, target, target_path,   (replay fingerprint)
//	                  note_path
//	engine_rules.go   path, root, file, filepath, filename, ...     (path_protection scan)
//	engine_rules.go   path, file, filepath, filename, directory,    (workspace_only check)
//	                  dir
//
// The disagreement was the defect, not any one list's contents. The policy rule read a list that
// omitted file_path and target_path while write_file and edit_file resolved them, so edit_file
// {"target_path": ".env"} reached the filesystem with no inspection at all (KOP-203).
//
// The package separates the two questions the old lists confused:
//
//  1. WHICH argument names the file this tool acts on. This has an answer by NAME, it must match
//     the tool exactly, and FileAliases / PathAliases are that answer.
//  2. COULD any argument value be a path. This has NO answer by name, because an MCP tool may call
//     its path argument anything at all. Candidates answers it from the value's SHAPE.
package pathargs

import (
	"encoding/json"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// MaxValueLen bounds a value that can name a file. PATH_MAX is 1024 bytes on the supported hosts,
// so a longer value cannot be a path the OS would accept: it is content.
const MaxValueLen = 1024

// FileAliases names the single FILE a tool acts on, in resolution order. write_file and edit_file
// resolve their destination from this list, so every reader that asks "which file does this call
// write" must read the same list or it will disagree with the tool, which is KOP-203.
var FileAliases = []string{"path", "file_path", "filepath", "file", "target_path", "target", "note_path"}

// PathAliases names every argument that can hold a filesystem path, file or directory. It is
// FileAliases plus the container and bare-name forms that read_file, list_directory, search_files,
// glob_files and inventory_projects accept.
var PathAliases = append(append([]string{}, FileAliases...),
	"root", "directory", "dir", "filename")

var tildePattern = regexp.MustCompile(`(^|[^A-Za-z0-9_])~(?:/|$)`)

// First returns the first key in keys that carries a non-empty string value.
func First(fields map[string]json.RawMessage, keys []string) (key, value string, ok bool) {
	for _, k := range keys {
		raw, present := fields[k]
		if !present {
			continue
		}
		var v string
		if err := json.Unmarshal(raw, &v); err != nil {
			continue
		}
		if strings.TrimSpace(v) == "" {
			continue
		}
		return k, v, true
	}
	return "", "", false
}

// FirstValue is First without the key, for callers that only want the path.
func FirstValue(fields map[string]json.RawMessage, keys []string) string {
	_, v, _ := First(fields, keys)
	return v
}

// Candidates returns every value in the arguments that COULD name a file: every string, at any
// depth and under any key, whose SHAPE allows it to be a path.
//
// It does not look an argument up by name. Every name list tried for this has been a bypass,
// because the list and the tool disagree about which argument is the path, and an MCP tool may
// name its path argument anything at all, so no list can be completed.
//
// The cost is that a short value that merely MENTIONS a protected path is treated as a path
// although the tool reads it as prose. That error is visible to the operator and recoverable. The
// error it replaces was a silent write to .env.
//
// This is deliberately NOT a raw scan of every value whatever its shape, which is what the
// hardline approval floor does. The floor can afford that because its patterns (authorized_keys,
// mkfs, rm -rf /) do not occur in ordinary content. A caller scanning for .env, roboticus.toml or
// /etc/ would deny routine writes, because those strings occur in documentation and source
// constantly. The shape test is what keeps a file's CONTENT out of the scan.
func Candidates(argsJSON string) []string {
	var decoded any
	if err := json.Unmarshal([]byte(argsJSON), &decoded); err != nil {
		return []string{argsJSON}
	}
	var out []string
	for _, v := range CollectStrings(decoded, nil) {
		if IsPathShaped(v) {
			out = append(out, v)
		}
	}
	return out
}

// IsPathShaped reports whether a value could be a filesystem path (see Candidates). It is
// permissive: a bare word is a valid relative path, so the only disqualifiers are the two that no
// path has, length and a line break.
func IsPathShaped(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || len(trimmed) > MaxValueLen {
		return false
	}
	return !strings.ContainsAny(trimmed, "\n\r")
}

// CollectStrings appends every string in a decoded JSON value, depth first. Nesting is bounded by
// encoding/json, which rejects a document deeper than its own limit before this sees it.
func CollectStrings(v any, out []string) []string {
	switch t := v.(type) {
	case string:
		out = append(out, t)
	case []any:
		for _, e := range t {
			out = CollectStrings(e, out)
		}
	case map[string]any:
		for _, e := range t {
			out = CollectStrings(e, out)
		}
	}
	return out
}

// LooksTraversal reports a value that climbs out of its base directory.
func LooksTraversal(value string) bool {
	cleaned := strings.ReplaceAll(value, "\\", "/")
	return cleaned == ".." ||
		strings.HasPrefix(cleaned, "../") ||
		strings.Contains(cleaned, "/../") ||
		strings.HasSuffix(cleaned, "/..")
}

// ContainsTilde reports a home-directory shortcut.
func ContainsTilde(value string) bool { return tildePattern.MatchString(value) }

// IsRooted reports a path that is absolute on this host or written POSIX-style from the root. A
// model writes "/tmp/x" on every host, and on Windows filepath.IsAbs rejects it for lacking a drive
// letter, so a check using filepath.IsAbs alone never fired there (Test (windows-latest), PR #471).
func IsRooted(p string) bool {
	return filepath.IsAbs(p) || path.IsAbs(filepath.ToSlash(p))
}

// Under reports whether p is base or lies inside it. Both are cleaned first, so "/a/b/../c" is
// judged as "/a/c" and a prefix match cannot be fooled by "/ab" matching base "/a".
func Under(p, base string) bool {
	cleanP := filepath.Clean(p)
	cleanBase := filepath.Clean(base)
	return cleanP == cleanBase || strings.HasPrefix(cleanP, cleanBase+string(filepath.Separator))
}
