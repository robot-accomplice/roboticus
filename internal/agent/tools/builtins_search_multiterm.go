package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// multiWordSearchTerms extracts distinct non-trivial terms (>= 3 runes) from a
// whitespace-separated query for multi-term fallback matching in search_files.
func multiWordSearchTerms(query string) []string {
	fields := strings.Fields(query)
	if len(fields) < 2 {
		return nil
	}
	seen := make(map[string]bool, len(fields))
	terms := make([]string, 0, len(fields))
	for _, f := range fields {
		t := strings.Trim(f, `"'.,;:!?()[]{}`)
		if len([]rune(t)) < 3 || seen[t] {
			continue
		}
		seen[t] = true
		terms = append(terms, t)
	}
	return terms
}

type multiTermHit struct {
	score int
	order int
	line  string
}

func searchFilesMultiTerm(tctx *Context, resolved string, terms []string, caseSensitive bool, limit int) []string {
	if limit <= 0 {
		limit = 50
	}
	var hits []multiTermHit
	maxWalk := 5000
	maxCollect := limit * 4
	order := 0

	binaryExts := map[string]bool{
		".exe": true, ".dll": true, ".so": true, ".bin": true,
		".png": true, ".jpg": true, ".gif": true, ".pdf": true,
		".zip": true, ".gz": true,
	}

	_ = tctx.GetFS().Walk(resolved, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || info.Size() > 1<<20 {
			return nil
		}
		maxWalk--
		if maxWalk <= 0 || len(hits) >= maxCollect {
			return filepath.SkipAll
		}
		if binaryExts[strings.ToLower(filepath.Ext(path))] {
			return nil
		}
		data, err := tctx.GetFS().ReadFile(path)
		if err != nil {
			return nil
		}
		content := string(data)
		searchContent := content
		if !caseSensitive {
			searchContent = strings.ToLower(content)
		}
		lines := strings.Split(content, "\n")
		searchLines := strings.Split(searchContent, "\n")
		relPath, _ := filepath.Rel(tctx.Workspace, path)
		if relPath == "" {
			relPath = path
		}
		for i, line := range searchLines {
			score := 0
			for _, term := range terms {
				if strings.Contains(line, term) {
					score++
				}
			}
			if score > 0 {
				hits = append(hits, multiTermHit{
					score: score,
					order: order,
					line:  fmt.Sprintf("%s:%d: %s", relPath, i+1, strings.TrimSpace(lines[i])),
				})
				order++
				if len(hits) >= maxCollect {
					return filepath.SkipAll
				}
			}
		}
		return nil
	})

	if len(hits) == 0 {
		return nil
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].order < hits[j].order
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.line
	}
	return out
}
