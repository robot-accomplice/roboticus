package main

import (
	"bufio"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// The one-time migration that seeds field doc-comments from the hand-authored docs/CONFIG.md
// (#325 Task 4). The hand-authored table already holds accurate Purpose/Dependency prose; this
// parses it, joins each row to its Go field by TOML path (via the unified walk's manifest), and
// emits a REVIEWABLE proposal of doc-comments to inject. Nothing is written to source here --
// the proposal is vetted first, because a wrong self-knowledge comment is worse than none.

var (
	// "## `[agent]` — AgentConfig (`config_types.go:95`)" / "## `[providers.<name>]` — ..."
	secRe = regexp.MustCompile(`^##\s+` + "`" + `\[([^\]]+)\]` + "`")
	// "| `key` | type | default | permitted | purpose | deps |"
	rowRe = regexp.MustCompile(`^\|\s*` + "`" + `([^` + "`" + `]+)` + "`" + `\s*\|(.*)$`)
)

// docRow is one parsed row of the hand-authored reference.
type docRow struct {
	Purpose string
	Deps    string
}

// parseHandAuthored reads a CONFIG.md-style table into full-TOML-path -> prose.
func parseHandAuthored(path string) (map[string]docRow, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	out := map[string]docRow{}
	section := ""
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if m := secRe.FindStringSubmatch(line); m != nil {
			// "providers.<name>" -> "providers": the dynamic segment is not part of the enum path.
			section = strings.TrimSuffix(strings.TrimSuffix(m[1], ".<name>"), "[]")
			continue
		}
		m := rowRe.FindStringSubmatch(line)
		if m == nil || section == "" {
			continue
		}
		key := strings.TrimSpace(m[1])
		if key == "Key" { // header row
			continue
		}
		cols := splitUnescapedPipes(m[2])
		if len(cols) < 5 {
			continue
		}
		purpose := strings.TrimSpace(cols[3])
		deps := strings.TrimSpace(cols[4])
		// Normalise the key to the enum/TOML path used by the walk: drop dynamic segments.
		norm := strings.ReplaceAll(strings.ReplaceAll(key, ".<name>", ""), "[]", "")
		out[section+"."+norm] = docRow{Purpose: purpose, Deps: deps}
	}
	return out, sc.Err()
}

// splitUnescapedPipes splits a markdown table row on column separators, honouring the `\|`
// escape used inside cells (enum lists render as "a \| b"). Splitting on raw "|" truncates
// those cells and silently loses prose.
func splitUnescapedPipes(s string) []string {
	var cols []string
	var cur strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && s[i+1] == '|' {
			cur.WriteByte('|')
			i++
			continue
		}
		if s[i] == '|' {
			cols = append(cols, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteByte(s[i])
	}
	cols = append(cols, cur.String())
	return cols
}

// imperativeLead flags a Purpose that is genuinely IMPERATIVE ("Enable X"), where the
// "<Field> is <purpose>" template produces awkward Go prose and a human should rewrite it.
// Deliberately narrow: words that are commonly a field's own name (Bind, Log, Set, Route,
// Store, Cap...) are excluded because "Bind address." is a noun phrase, not an imperative,
// and flagging those buries the real rewrites in noise.
var imperativeLead = regexp.MustCompile(`^(Enable|Disable|Allow|Deny|Require|Prevent|Force|Skip|Reject|Gate|Turn)\b`)

// runMigrationProposal joins the hand-authored prose to the live field manifest and prints a
// proposal: for every field that still lacks a doc-comment but HAS hand-authored prose, the
// doc-comment to insert, and its source location. Fields flagged REVIEW need a human rewrite.
func runMigrationProposal(coreDir, handAuthored string) error {
	rows, err := parseHandAuthored(handAuthored)
	if err != nil {
		return fmt.Errorf("parse %s: %w", handAuthored, err)
	}
	recs, err := collectFieldRecords(coreDir)
	if err != nil {
		return err
	}

	var matched, flagged, missing int
	for _, r := range recs {
		if r.HasDoc {
			continue
		}
		row, ok := rows[r.TOMLPath]
		if !ok || row.Purpose == "" || row.Purpose == "—" {
			missing++
			fmt.Printf("NOPROSE\t%s\t%s.%s\t%s:%d\n", r.TOMLPath, r.Struct, r.GoField, r.File, r.Line)
			continue
		}
		purpose := strings.TrimRight(row.Purpose, ".") + "." + depsSuffix(row.Deps)
		tagWord := "OK"
		if imperativeLead.MatchString(row.Purpose) {
			tagWord = "REVIEW"
			flagged++
		}
		matched++
		fmt.Printf("%s\t%s\t%s.%s\t%s:%d\t// %s is %s\n",
			tagWord, r.TOMLPath, r.Struct, r.GoField, r.File, r.Line,
			r.GoField, decapitalize(purpose))
	}
	fmt.Fprintf(os.Stderr,
		"\nproposal: %d fields matched hand-authored prose (%d flagged REVIEW for verb-phrase rewrite), %d have no prose and need fresh authoring\n",
		matched, flagged, missing)
	return nil
}

// depsSuffix renders the hand-authored Dependencies cell as a parenthetical clause, or "" when it
// carries no information. Those cells are terse FRAGMENTS ("validated", "with `x`", a bare
// identifier), not sentences, so appending them after a period produces run-on prose. Validation
// noise is dropped (the Permitted column already states the range); a bare identifier is rendered
// as an explicit dependency.
func depsSuffix(deps string) string {
	d := strings.TrimSpace(deps)
	if d == "" || d == "—" {
		return ""
	}
	low := strings.ToLower(d)
	if low == "none" || strings.HasPrefix(low, "validated") || strings.HasPrefix(low, "required") {
		return ""
	}
	// A bare identifier means "depends on this field".
	if !strings.ContainsAny(d, " `") {
		return " (with `" + d + "`)"
	}
	return " (" + d + ")"
}

// properNouns keep their capital when a Purpose is lowercased into "<Field> is <purpose>";
// lowercasing them ("chrome DevTools port") is worse than the stray capital it avoids.
var properNouns = map[string]bool{
	"Chrome": true, "Telegram": true, "Discord": true, "Signal": true, "WhatsApp": true,
	"Matrix": true, "Obsidian": true, "Ollama": true, "DeepSeek": true, "GitHub": true,
	"Proton": true, "HuggingFace": true, "Linear": true, "Notion": true, "Slack": true,
	"Google": true, "OpenAI": true, "Anthropic": true, "Claude": true, "Carbonyl": true,
}

func decapitalize(s string) string {
	if s == "" {
		return s
	}
	// Leave acronyms/identifiers alone (e.g. "HTTP ...", "IMAP ...").
	if len(s) > 1 && s[1] >= 'A' && s[1] <= 'Z' {
		return s
	}
	if first, _, _ := strings.Cut(s, " "); properNouns[strings.TrimRight(first, ".,;:")] {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}
