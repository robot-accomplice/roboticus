package productknowledge

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The curated configuration guide must not contradict the generated reference.
//
// WHY THIS GATE EXISTS: docs/CONFIG.md is generated from the Go structs and is therefore
// authoritative about defaults. docs/configuration.md is hand-written and restates the default for
// 90 of those same settings. That duplication drifted, silently, and produced documentation that was
// wrong about things that matter: the guide told operators that treasury.daily_cap defaults to 5.0
// when the code says 2000, and gave per_payment_cap as 1.0 against an actual 100. Someone reading
// the guide to understand their spend exposure was off by two to three orders of magnitude.
//
// 35 of the 90 shared keys disagreed when this was first measured. That is not a typo, it is a
// missing feedback loop: nothing ever compared the two, so every future edit to a struct default
// silently invalidated a line of prose. Fixing the 35 values without this gate would just restart
// the same drift.
//
// The gate compares only what CAN be compared, and the normalisation below is deliberately narrow.
// It forgives NOTATION (the generator writes <dataDir> where the guide writes ~/.roboticus, and
// `unset` where the guide writes `-`) and skips values the generator summarises rather than states
// (a list rendered as "3 entries" carries no default to check). It does not forgive a different
// number, a different string, or a different boolean. A looser normaliser would pass this test while
// leaving the defect it exists to catch.
func TestCuratedGuideAgreesWithGeneratedReferenceOnDefaults(t *testing.T) {
	root := repoRootForDocs(t)
	generated := parseConfigDocDefaults(t, filepath.Join(root, "docs", "CONFIG.md"))
	curated := parseConfigDocDefaults(t, filepath.Join(root, "docs", "configuration.md"))

	if len(generated) == 0 || len(curated) == 0 {
		t.Fatalf("parsed no defaults (generated=%d curated=%d); the parser has drifted from the doc format",
			len(generated), len(curated))
	}

	type disagreement struct{ key, gen, cur string }
	var found []disagreement
	shared := 0
	for key, cur := range curated {
		gen, ok := generated[key]
		if !ok {
			continue
		}
		shared++
		g, c := normalizeDefault(gen), normalizeDefault(cur)
		if g == skipDefaultComparison || c == skipDefaultComparison {
			continue
		}
		if g != c {
			found = append(found, disagreement{key, gen, cur})
		}
	}
	if shared == 0 {
		t.Fatal("no shared keys between the two docs; the parser is not matching sections and keys")
	}

	sort.Slice(found, func(a, b int) bool { return found[a].key < found[b].key })
	for _, d := range found {
		t.Errorf("%s: docs/CONFIG.md (generated from source) says %q, docs/configuration.md says %q",
			d.key, d.gen, d.cur)
	}
	if len(found) > 0 {
		t.Logf("%d of %d shared settings disagree. docs/CONFIG.md is generated from the Go structs and "+
			"wins; correct docs/configuration.md, or run `just gen-config-doc` if the struct changed.",
			len(found), shared)
	}
}

// skipDefaultComparison marks a value the generated reference summarises rather than states, so
// there is nothing to compare against. It is returned instead of "" so it cannot collide with a
// genuinely empty default.
const skipDefaultComparison = "\x00skip"

var (
	docHeadingRe   = regexp.MustCompile("^#+\\s*`?\\[([^\\]]+)\\]`?")
	entryCountRe   = regexp.MustCompile(`^\d+ entries?$`)
	trailingNoteRe = regexp.MustCompile(`\s*\(.*\)$`)
)

// parseConfigDocDefaults reads (section, key) -> default from a markdown config table. Both docs put
// the key in column 1 and the default in column 3 under a `[section]` heading. Only the FIRST
// occurrence of a key within a section is taken, matching how a reader resolves a repeated row.
func parseConfigDocDefaults(t *testing.T, path string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	out := map[string]string{}
	section := ""
	for _, line := range strings.Split(string(raw), "\n") {
		s := strings.TrimSpace(line)
		if m := docHeadingRe.FindStringSubmatch(s); m != nil {
			// The guide heads provider tables `[providers.<name>]` while the generated reference
			// uses the same shape, so the leading segment is what identifies the section.
			section = strings.Split(m[1], ".")[0]
			continue
		}
		if section == "" || !strings.HasPrefix(s, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(s, "|"), "|")
		if len(cells) < 3 {
			continue
		}
		key := strings.Trim(strings.TrimSpace(cells[0]), "` ")
		if key == "" || strings.EqualFold(key, "field") || strings.EqualFold(key, "key") {
			continue
		}
		// The markdown separator row (|---|---|) is not data.
		if strings.Trim(key, "-: ") == "" {
			continue
		}
		id := section + "." + key
		if _, seen := out[id]; seen {
			continue
		}
		out[id] = strings.Trim(strings.TrimSpace(cells[2]), "` ")
	}
	return out
}

// normalizeDefault forgives NOTATION only. See the gate's comment for why it is deliberately narrow.
func normalizeDefault(v string) string {
	s := strings.ToLower(strings.TrimSpace(v))
	// Backticks are markdown formatting and never part of a value. They are removed WHOLESALE rather
	// than trimmed from the ends, because a value carrying a gloss -- "`0` (auto: 3)" -- ends in the
	// gloss, so trimming the ends leaves the inner backtick behind and every such row reads as a
	// disagreement with the bare "0" the generator emits.
	s = strings.ReplaceAll(s, "`", "")
	// "3 entries" is the generator summarising a list; there is no value to compare.
	if entryCountRe.MatchString(s) {
		return skipDefaultComparison
	}
	// A parenthetical gloss such as "0 (auto)" annotates the value rather than changing it.
	s = trailingNoteRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(strings.Trim(strings.TrimSpace(s), `"'`))
	// The generator writes the data directory symbolically; the guide spells out the default location.
	s = strings.ReplaceAll(s, "<datadir>", "~/.roboticus")
	// Every spelling of "no value set" is the same fact.
	switch s {
	case "", "-", "unset", "none", "empty", "[]", "{}", "n/a":
		return ""
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return s
}

func repoRootForDocs(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for range 6 {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatal("could not locate the repository root from the test working directory")
	return ""
}
