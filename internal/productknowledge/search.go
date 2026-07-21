package productknowledge

import (
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"
	"unicode"
)

type Result struct {
	SourceID   string
	Path       string
	Title      string
	Categories []string
	Score      int
}

type Index struct {
	repoRoot string
	manifest Manifest
	sources  []indexedSource
}

type indexedSource struct {
	source Source
	title  string
	text   string
}

const minSourceMatchScore = 3

// BuildIndex builds the answer-time index from a repo/install root on disk.
func BuildIndex(repoRoot string, manifest Manifest) (*Index, error) {
	return BuildIndexFS(os.DirFS(repoRoot), manifest, repoRoot)
}

// BuildIndexFS builds the index from any fs.FS (an embedded pack or os.DirFS(root)). It uses
// answer-time validation (sources readable; derivation source_scan code dirs NOT required), so
// it loads from the embedded pack or a docs-only install. rootLabel is a human-readable origin
// for diagnostics only.
func BuildIndexFS(fsys fs.FS, manifest Manifest, rootLabel string) (*Index, error) {
	if err := validateManifestForServe(fsys, manifest); err != nil {
		return nil, err
	}
	idx := &Index{repoRoot: rootLabel, manifest: manifest}
	for _, source := range manifest.Sources {
		data, err := fs.ReadFile(fsys, source.Path)
		if err != nil {
			return nil, err
		}
		text := string(data)
		idx.sources = append(idx.sources, indexedSource{
			source: source,
			title:  firstMarkdownHeading(text, source.ID),
			text:   strings.ToLower(text),
		})
	}
	return idx, nil
}

func (i *Index) Search(query string, limit int) []Result {
	if i == nil || strings.TrimSpace(query) == "" {
		return nil
	}
	if limit <= 0 {
		limit = 5
	}
	terms := queryTerms(query)
	if len(terms) == 0 {
		return nil
	}

	results := make([]Result, 0, len(i.sources))
	for _, source := range i.sources {
		score := scoreSource(source, terms)
		if score < minSourceMatchScore {
			continue
		}
		results = append(results, Result{
			SourceID:   source.source.ID,
			Path:       source.source.Path,
			Title:      source.title,
			Categories: append([]string(nil), source.source.Categories...),
			Score:      score,
		})
	}
	sort.SliceStable(results, func(a, b int) bool {
		if results[a].Score != results[b].Score {
			return results[a].Score > results[b].Score
		}
		return results[a].Path < results[b].Path
	})
	if len(results) > limit {
		results = results[:limit]
	}
	return results
}

func (i *Index) SummaryFor(query string, limit int) string {
	if !IsRoboticusProductQuestion(query) {
		return ""
	}
	return i.SourceSummaryFor(query, limit)
}

func (i *Index) SourceSummaryFor(query string, limit int) string {
	results := i.Search(query, limit)
	if len(results) == 0 {
		return "Source-backed Roboticus product knowledge: no matching source was found. This is a documentation coverage gap; do not infer product behavior from memory or generic capability claims."
	}
	var b strings.Builder
	b.WriteString("Source-backed Roboticus product knowledge:\n")
	for _, result := range results {
		_, _ = fmt.Fprintf(&b, "- %s (%s)\n", result.Title, result.Path)
	}
	b.WriteString("Use these sources as authority. Live access, configured credentials, provider health, and daemon state still require runtime evidence.")
	return strings.TrimSpace(b.String())
}

func IsRoboticusProductQuestion(query string) bool {
	lower := strings.ToLower(strings.Join(strings.Fields(query), " "))
	if lower == "" {
		return false
	}
	if !strings.Contains(lower, "roboticus") {
		return false
	}
	return containsAnyTerm(lower, []string{
		"setup", "set up", "configure", "configuration", "install", "upgrade",
		"daemon", "service", "ui", "web ui", "tui", "cli", "settings", "agency",
		"autonomy", "mail", "email", "imap", "pop3", "smtp", "proton", "voice",
		"camera", "vision", "multimodal", "cron", "scheduler", "memory", "plugin",
		"skill", "model", "provider", "troubleshoot", "release", "soak", "benchmark",
	})
}

func scoreSource(source indexedSource, terms []string) int {
	score := 0
	title := strings.ToLower(source.title)
	path := strings.ToLower(source.source.Path)
	categoryText := strings.ToLower(strings.Join(source.source.Categories, " "))
	for _, term := range terms {
		switch {
		case term == "roboticus" || term == "duncan":
			continue
		case strings.Contains(title, term):
			score += 8
		case strings.Contains(categoryText, term):
			score += 5
		case strings.Contains(path, term):
			score += 3
		case strings.Contains(source.text, term):
			score++
		}
	}
	return score
}

func firstMarkdownHeading(text, fallback string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "# "))
		}
	}
	return fallback
}

func queryTerms(query string) []string {
	fields := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-'
	})
	seen := map[string]bool{}
	var terms []string
	for _, field := range fields {
		field = strings.TrimSpace(field)
		if len(field) < 3 || seen[field] || stopWords[field] {
			continue
		}
		seen[field] = true
		terms = append(terms, field)
	}
	return terms
}

func containsAnyTerm(text string, terms []string) bool {
	for _, term := range terms {
		if strings.Contains(text, term) {
			return true
		}
	}
	return false
}

var stopWords = map[string]bool{
	"and":   true,
	"are":   true,
	"can":   true,
	"for":   true,
	"how":   true,
	"the":   true,
	"this":  true,
	"what":  true,
	"when":  true,
	"where": true,
	"with":  true,
	"you":   true,
	"your":  true,
}
