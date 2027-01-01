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
	// text is lowercased for matching; raw keeps the original so an excerpt reads as written.
	// Matching on a lowercased copy and quoting from it would hand the agent mangled config keys.
	text string
	raw  string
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
			raw:    text,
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

	// A dotted config key is resolved structurally, not by term frequency. See configKeyHint: a
	// precise identifier produces the FEWEST terms, so term scoring rates the most precise query
	// possible as the weakest one.
	hint := configKeyHintFor(query)

	results := make([]Result, 0, len(i.sources))
	for _, source := range i.sources {
		score := scoreSource(source, terms) + hint.score(source)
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
	if !IsKoposProductQuestion(query) {
		return ""
	}
	return i.SourceSummaryFor(query, limit)
}

// rawFor returns a source's original text by id.
func (i *Index) rawFor(sourceID string) string {
	for _, src := range i.sources {
		if src.source.ID == sourceID {
			return src.raw
		}
	}
	return ""
}

func (i *Index) SourceSummaryFor(query string, limit int) string {
	results := i.Search(query, limit)
	if len(results) == 0 {
		return "Source-backed Roboticus product knowledge: no matching source was found. This is a documentation coverage gap; do not infer product behavior from memory or generic capability claims."
	}
	// Return what the sources SAY. A bibliography was the whole answer here for the pack's entire
	// life, and the agent has no way to open a path: the pack is embedded in the binary, so
	// read_file cannot reach it and no other tool serves its content. Naming an authority the
	// reader cannot consult is indistinguishable from having none.
	terms := queryTerms(query)
	var b strings.Builder
	b.WriteString("Source-backed Roboticus product knowledge:\n")
	spent := 0
	quoted := 0
	for _, result := range results {
		_, _ = fmt.Fprintf(&b, "\n- %s (%s)\n", result.Title, result.Path)
		if spent >= excerptTotalBudget {
			continue
		}
		budget := min(excerptCharBudget, excerptTotalBudget-spent)
		excerpt := excerptFor(i.rawFor(result.SourceID), query, terms, budget)
		if excerpt == "" {
			continue
		}
		b.WriteString(excerpt)
		b.WriteString("\n")
		spent += len(excerpt)
		quoted++
	}
	if quoted == 0 {
		// The sources matched on term frequency but no single passage did. Say so rather than
		// leaving the agent to read a bare list as if it were an answer.
		b.WriteString("\nNo passage in these sources matched closely enough to quote; treat them as leads, not as an answer.\n")
	}
	b.WriteString("\nUse these sources as authority. Live access, configured credentials, provider health, and daemon state still require runtime evidence.")
	return strings.TrimSpace(b.String())
}

func IsKoposProductQuestion(query string) bool {
	lower := strings.ToLower(strings.Join(strings.Fields(query), " "))
	if lower == "" {
		return false
	}
	// Product-knowledge search is GATED on the query naming the product, so this list decides
	// whether the agent can answer questions about itself at all. It accepts the former name as
	// well: renaming the product without widening this gate would silently stop "what is
	// kopos's config directory" from resolving, and the agent would answer from assumption
	// rather than from the pack -- the exact self-knowledge failure that cost a release-gate
	// scenario on 2026-08-18.
	if !strings.Contains(lower, "kopos") && !strings.Contains(lower, "roboticus") {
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
		case term == "kopos" || term == "roboticus" || term == "duncan":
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
