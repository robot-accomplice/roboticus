package tools

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// suggestClosestSiblingFiles returns up to limit filenames in resolved's parent
// directory that best match the missing basename (#467). Never traverses outside
// the already-sandbox-verified parent directory and skips hidden dotfiles unless
// the caller explicitly asked for a dotfile.
func suggestClosestSiblingFiles(resolved string, limit int) []string {
	if limit <= 0 || strings.TrimSpace(resolved) == "" {
		return nil
	}
	dir := filepath.Dir(resolved)
	wantName := filepath.Base(resolved)
	if wantName == "" || wantName == "." || wantName == string(filepath.Separator) {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return nil
	}

	wantHidden := strings.HasPrefix(wantName, ".")
	wantLower := strings.ToLower(wantName)
	wantExt := strings.ToLower(filepath.Ext(wantName))
	wantStem := strings.TrimSuffix(wantLower, wantExt)
	wantTokens := filenameTokens(wantStem)

	type scored struct {
		name  string
		score int
		diff  int
	}
	var matches []scored
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !wantHidden && strings.HasPrefix(name, ".") {
			continue
		}
		candLower := strings.ToLower(name)
		candExt := strings.ToLower(filepath.Ext(name))
		candStem := strings.TrimSuffix(candLower, candExt)
		candTokens := filenameTokens(candStem)

		score := 0
		for tok := range wantTokens {
			if candTokens[tok] {
				score += 4
			}
		}
		if wantStem != "" && candStem != "" && (strings.Contains(wantStem, candStem) || strings.Contains(candStem, wantStem)) {
			score += 3
		}
		if score == 0 {
			continue
		}
		if wantExt != "" && candExt == wantExt {
			score += 1
		}
		diff := len(name) - len(wantName)
		if diff < 0 {
			diff = -diff
		}
		matches = append(matches, scored{name: name, score: score, diff: diff})
	}
	if len(matches) == 0 {
		return nil
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		if matches[i].diff != matches[j].diff {
			return matches[i].diff < matches[j].diff
		}
		return matches[i].name < matches[j].name
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]string, len(matches))
	for i, m := range matches {
		out[i] = m.name
	}
	return out
}

func filenameTokens(stem string) map[string]bool {
	parts := strings.FieldsFunc(stem, func(r rune) bool {
		return r == '_' || r == '-' || r == '.' || r == ' '
	})
	tokens := make(map[string]bool, len(parts))
	for _, p := range parts {
		if len(p) >= 2 {
			tokens[p] = true
		}
	}
	return tokens
}
