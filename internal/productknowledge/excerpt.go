// excerpt.go — returning what a source SAYS, not just that it exists.
//
// The product-knowledge tool used to answer every question with a bibliography: a list of titles
// and paths, followed by "use these sources as authority". The agent has no way to open them. The
// pack lives in an EMBEDDED filesystem inside the binary, so read_file cannot reach it and no other
// tool returns its content, which means the authority it was told to use was unreachable.
//
// The effect was a capability that looked wired and could not work. Asked what
// `agent.autonomy_max_react_turns` does, the agent received five document names and nothing else --
// so it either declined or answered from memory, which is the confabulation the pack exists to
// prevent. KOP-92 (#325)'s bar ("there is nothing about its own configuration the agent cannot explain") was
// not merely unverified; it was unmeetable through this path.
//
// The fix is here rather than in a new tool: the search seam already holds every source's full
// text, so the content was one function away the whole time.

package productknowledge

import (
	"sort"
	"strings"
)

const (
	// excerptCharBudget bounds ONE source's excerpt. Large enough for a config table row plus its
	// heading, small enough that five sources cannot swamp a turn's context.
	excerptCharBudget = 700
	// excerptTotalBudget bounds the whole tool result. Tool results are already context-cost
	// bounded downstream; this keeps the shaping honest at the source rather than relying on a
	// truncation that would cut mid-sentence.
	excerptTotalBudget = 2600
	// excerptContextLines is how many lines around a matching line are kept. A markdown table row
	// or a doc-comment bullet is self-contained; its neighbours are usually the rest of the answer.
	excerptContextLines = 2
	// exactIdentifierBonus outranks any plausible count of generic term hits, so the line carrying
	// the queried identifier verbatim always wins over prose that merely shares its words.
	exactIdentifierBonus = 100
	// minIdentifierLen keeps a short trailing segment (".id", ".url") from matching half the corpus
	// as if it were a distinctive symbol.
	minIdentifierLen = 6
	// sectionScopedRowBonus outranks even an exact dotted match elsewhere in the corpus: a
	// reference row under the queried section is the authoritative statement of that field.
	sectionScopedRowBonus = 1000
	// ellipsisLine marks where lines were skipped, so a reader can tell a gap from adjacency.
	ellipsisLine = "...\n"
	// configKeyHintScore lifts a source that documents the queried field clear of
	// minSourceMatchScore on its own, so an exact identifier lookup no longer depends on the query
	// happening to contain three ordinary words.
	configKeyHintScore = 20
)

// excerptFor returns the most query-relevant passage of a source, with the nearest preceding
// markdown heading for orientation. Empty when nothing in the text matches.
//
// It scores LINES rather than paragraphs because the highest-value answers in this corpus are
// single lines: a generated config table row carries a field's type, default, permitted values and
// purpose in one row, and returning the surrounding page would bury it.
func excerptFor(raw, query string, terms []string, budget int) string {
	if strings.TrimSpace(raw) == "" || len(terms) == 0 {
		return ""
	}
	// A dotted config key is an IDENTIFIER, not a phrase, and the line carrying it verbatim is the
	// answer. queryTerms splits "agent.autonomy_max_react_turns" into generic words, so without
	// this a prose line matching three of them outranks the generated table row that states the
	// field's type, default, permitted values and purpose. That is not semantic matching standing
	// in for meaning: it is an exact lookup of a symbol the corpus spells the same way.
	// Both spellings, because the corpus uses both: a query names the field by its full TOML path
	// (agent.autonomy_max_react_turns) while the generated reference lists the bare key under a
	// [agent] section heading. Matching only the dotted form would miss the one row that actually
	// answers the question.
	identifiers := identifierForms(query)
	// A bare key is NOT distinctive: `enabled`, `id`, `path` and `timeout_seconds` each appear
	// under dozens of sections, so matching one alone lands on an arbitrary section's row and
	// answers a different question confidently. The reference's structure is what disambiguates --
	// the row lives under its section heading -- so a dotted query is resolved section-scoped.
	section, keys := configKeyParts(query)
	lines := strings.Split(raw, "\n")
	type scored struct {
		idx   int
		score int
	}
	var hits []scored
	heading := ""
	inSection := false
	for idx, line := range lines {
		lower := strings.ToLower(line)
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			heading = lower
			inSection = section != "" && headingNamesSection(heading, section)
		}
		score := 0
		for _, term := range terms {
			if strings.Contains(lower, term) {
				score++
			}
		}
		for _, ident := range identifiers {
			if containsIdentifier(lower, ident) {
				score += exactIdentifierBonus
				break
			}
		}
		// The definitive hit: the reference row for THIS key, under THIS section. It outranks a
		// same-named key from any other section, which is the only way `agent.id` and
		// `mcp.servers.id` stop answering each other's questions.
		if inSection {
			for _, key := range keys {
				if strings.Contains(lower, "`"+key+"`") {
					score += sectionScopedRowBonus
					break
				}
			}
		}
		if score > 0 {
			hits = append(hits, scored{idx: idx, score: score})
		}
	}
	if len(hits) == 0 {
		return ""
	}
	// Best-matching lines first; earliest wins a tie so the excerpt reads in document order for
	// equally-relevant matches rather than in an order that shifts between runs.
	sort.SliceStable(hits, func(a, b int) bool {
		if hits[a].score != hits[b].score {
			return hits[a].score > hits[b].score
		}
		return hits[a].idx < hits[b].idx
	})

	// Windows are admitted in SCORE order and only while they fit, then rendered in document
	// order. Rendering the whole selection under a budget instead would truncate from the top of
	// the document, so an earlier low-scoring hit crowds out the best one and the answer to the
	// question asked never appears -- which is exactly what happened: a query for
	// a2a.max_message_size came back with a [models] row because that row sits earlier in the file.
	// When the query resolves to an EXACT identifier, only exact hits are admitted. Anything else
	// is a line that merely shares a word, and admitting it is actively harmful: the excerpt
	// renders in document order, so a weaker hit sitting EARLIER in the file renders first and
	// consumes the budget before the row the question was about is ever reached. A query for
	// daemon.pid_file came back with four unrelated [server] rows for exactly this reason.
	exactOnly := hits[0].score >= exactIdentifierBonus

	keep := map[int]bool{}
	var ordered []int
	used := 0
	for _, hit := range hits {
		if exactOnly && hit.score < exactIdentifierBonus {
			break
		}
		// An exact row match is SELF-CONTAINED: a generated reference row states its field's type,
		// default, permitted values and purpose on one line, and its neighbours are unrelated
		// fields. Padding it with context spends the budget on rows nobody asked about -- and
		// because the excerpt renders in document order, those neighbours are rendered FIRST and
		// crowd out the row the question was about. Context is for prose, where the surrounding
		// lines are the rest of the thought.
		context := excerptContextLines
		if hit.score >= exactIdentifierBonus {
			context = 0
		}
		start := max(0, hit.idx-context)
		end := min(len(lines)-1, hit.idx+context)
		cost := 0
		var window []int
		for i := start; i <= end; i++ {
			if !keep[i] {
				window = append(window, i)
				cost += len(lines[i]) + 1
			}
		}
		// The best hit is always admitted, even alone and even if it is long: an excerpt that
		// omits the line the question was about is worse than a long one.
		if len(ordered) > 0 && used+cost > budget {
			break
		}
		for _, i := range window {
			keep[i] = true
			ordered = append(ordered, i)
		}
		used += cost
	}
	sort.Ints(ordered)

	// hits is sorted by score, so hits[0] is the line that actually answers the question. It is
	// passed through because rendering is in DOCUMENT order: a lower-scoring line sitting earlier in
	// the file renders first, and without this the answer can be evicted by its own neighbours.
	return renderExcerpt(lines, ordered, budget, hits[0].idx)
}

// renderExcerpt joins the kept lines in document order, inserting an ellipsis where lines were
// skipped so the reader can tell a gap from adjacency, and stops at the budget on a line boundary.
//
// Each kept line is labelled with the heading that governs IT, emitted whenever that heading
// changes. A bare table row does not carry its own section, so the heading is what says which
// setting the row describes -- and the selection deliberately admits non-adjacent rows in SCORE
// order, so consecutive kept lines routinely come from different sections.
//
// Labelling the whole excerpt with one heading (the one above the first kept line) is what KOP-151 (#388)
// was: a [providers] row rendered under `## [agent]`, which the answerer's prompt then resolved to
// `agent.format` by correctly applying the rule it was given. Attribution has to be per-line
// because the gap is where the section changes.
func renderExcerpt(lines []string, ordered []int, budget int, mustInclude int) string {
	var b strings.Builder
	prev := -1
	lastHeading := ""
	for _, idx := range ordered {
		line := strings.TrimRight(lines[idx], " \t")

		// A line that IS a heading labels itself; emitting the same text above it prints it twice.
		heading := ""
		selfHeading := strings.HasPrefix(strings.TrimSpace(line), "#")
		if !selfHeading {
			if h := nearestHeadingAbove(lines, idx); h != "" && h != lastHeading {
				heading = h
			}
		}

		// A heading and the row it labels are costed TOGETHER, because a heading exists only to say
		// which section the following row belongs to. Charging them separately let the heading fit,
		// the row then miss the budget, and the excerpt end on a bare `## [models]` naming a section
		// but no setting -- which cost three fields their retrievability outright.
		gap := prev >= 0 && idx > prev+1
		cost := len(line) + 1
		if gap {
			cost += len(ellipsisLine)
		}
		if heading != "" {
			cost += len(heading) + 1
		}
		// THE BEST-SCORING LINE IS NEVER EVICTED, and this is not the same rule as "the first line is
		// always emitted".
		//
		// Selection admits by SCORE; rendering walks in DOCUMENT order. Heading costs are added HERE
		// and were never counted during selection, so the budget runs out mid-render -- and what it
		// drops is whatever sits latest in the file, which is routinely the highest-scoring row.
		// Measured: camera.enabled scored 1102 (an exact identifier inside its own [camera] section,
		// the top hit of the whole document) at line 690, and the rendered excerpt stopped at 583 of
		// 700 characters having emitted only [models] rows from line ~180. The answer was selected and
		// then thrown away by its own neighbours. Nine `.enabled` fields failed the release gate this
		// way, all of them fields whose section sits late in the reference.
		if b.Len() > 0 && b.Len()+cost > budget && idx != mustInclude {
			break
		}
		if gap {
			b.WriteString(ellipsisLine)
		}
		if heading != "" {
			b.WriteString(heading)
			b.WriteString("\n")
		}
		if selfHeading {
			lastHeading = strings.TrimSpace(line)
		} else if heading != "" {
			lastHeading = heading
		}
		b.WriteString(line)
		b.WriteString("\n")
		prev = idx
	}
	return strings.TrimSpace(b.String())
}

// nearestHeadingAbove finds the closest markdown heading at or above idx.
func nearestHeadingAbove(lines []string, idx int) string {
	for i := idx; i >= 0; i-- {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, "#") {
			return trimmed
		}
	}
	return ""
}

// identifierForms returns the spellings a queried config key can take in the corpus: the full
// dotted TOML path as asked, and the bare final segment as the generated reference lists it under
// its section heading. Short or multi-word queries yield nothing, so ordinary prose questions fall
// back to term scoring rather than matching on a stray word.
func identifierForms(query string) []string {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" || strings.ContainsAny(q, " \t") {
		return nil
	}
	forms := []string{q}
	if _, tail, found := strings.Cut(q, "."); found {
		if tail = strings.TrimSpace(tail); len(tail) >= minIdentifierLen {
			forms = append(forms, tail)
		}
	}
	return forms
}

// configKeyParts splits a dotted TOML path into the section its reference row lives under and the
// bare key that row names. Returns empty strings for anything that is not a dotted key, so prose
// questions are unaffected.
//
// The section is the FIRST segment: the generated reference groups by top-level section heading
// (## `[agent]`), so `agent.autonomy_max_react_turns` and a nested `mcp.servers.timeout_seconds`
// both resolve to the heading they are actually printed under.
func configKeyParts(query string) (section string, keys []string) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" || strings.ContainsAny(q, " \t") || !strings.Contains(q, ".") {
		return "", nil
	}
	head, rest, _ := strings.Cut(q, ".")
	if head == "" || rest == "" {
		return "", nil
	}
	// The reference prints the display key VERBATIM, and a nested field keeps its intermediate
	// path: models.local_chat_host.gpu_layers appears as `local_chat_host.gpu_layers` under
	// [models], never as a bare `gpu_layers`. Matching only the last segment missed every nested
	// field.
	keys = append(keys, rest)
	// An array-of-tables field is printed with the repeat marker: mcp.servers.args appears as
	// `servers[].args`. That spelling is generated, not incidental, so it is matched directly
	// rather than falling back to the bare last segment, which for `args` or `url` would match
	// half the reference.
	if idx := strings.Index(rest, "."); idx >= 0 {
		// Array of tables: mcp.servers.args -> `servers[].args`.
		keys = append(keys, rest[:idx]+"[]"+rest[idx:])
		// MAP of tables, where the key is the operator's own name for the entry:
		// models.policy.reason_codes -> `policy.<name>.reason_codes`. Both markers are emitted by
		// the generator, so both are matched rather than guessed at.
		keys = append(keys, rest[:idx]+".<name>"+rest[idx:])
	}
	if idx := strings.LastIndex(rest, "."); idx >= 0 {
		if last := rest[idx+1:]; last != "" {
			keys = append(keys, last)
		}
	}
	return head, keys
}

// configKeyHint resolves a dotted TOML path against the generated reference's STRUCTURE rather
// than against term frequency.
//
// THE DEFECT IT FIXES. scoreSource awards a body-text match +1, against a minSourceMatchScore
// floor of 3. Titles, paths and categories are worth 3 to 8, so a source only clears the floor on
// a body match if the query yields three or more distinct words. A config key yields one or two --
// "agent.id" reduces to a single usable term, since "id" is below the length floor -- so the most
// precise question the corpus can be asked scored lowest and was discarded before ranking. The
// tool answered "no matching source was found" for 219 of 469 configuration fields while the
// reference documenting every one of them sat in the index.
//
// The fix is structural because the corpus is: the reference prints one row per field under its
// section heading, so `agent.id` is a row naming `id` under `[agent]`. That is an exact lookup of
// a symbol, not a phrase match standing in for meaning.
type configKeyHint struct {
	section string
	keys    []string
}

func configKeyHintFor(query string) configKeyHint {
	section, keys := configKeyParts(query)
	return configKeyHint{section: section, keys: keys}
}

// score returns the weight a source earns for actually documenting the queried field. Zero for a
// non-config query, so prose questions rank exactly as they did before.
func (h configKeyHint) score(source indexedSource) int {
	if h.section == "" || len(h.keys) == 0 {
		return 0
	}
	if !strings.Contains(source.text, "["+h.section+"]") {
		return 0
	}
	for _, key := range h.keys {
		if strings.Contains(source.text, "`"+key+"`") {
			return configKeyHintScore
		}
	}
	return 0
}

// containsIdentifier reports whether line contains ident as a WHOLE identifier rather than as a
// substring of a longer one.
//
// THE DEFECT THIS CLOSES: identifierForms yields the bare key alongside the dotted path, and the bare
// key of a config field is routinely a generic word. Matched as a naked substring, `enabled` hits
// `delegation_enabled` and `grounding_judge_enabled`, and `timeout_seconds` hits
// `per_provider_timeout_seconds` -- so those lines collected the exact-identifier bonus and the row
// actually being asked about lost. Querying learning.enabled returned the [agent] section's
// delegation rows and never [learning] at all, and the model correctly reported that the setting was
// not in its excerpts.
//
// 12 of the 22 residual failures in a 490-field sweep were this one defect, every one of them a field
// whose bare key is a common word: enabled (x3), timeout_seconds (x2), url, tier, threshold,
// sample_rate, device_id, directory, source.
//
// Identifier characters are [a-z0-9_] and a '.' continues a dotted path, so a match must not be
// flanked by either. That admits the forms the corpus actually uses -- a backticked table cell
// (`enabled`), a TOML assignment (enabled = false) and a sentence mention -- while rejecting the
// longer-key case that caused this.
func containsIdentifier(line, ident string) bool {
	if ident == "" {
		return false
	}
	for from := 0; ; {
		idx := strings.Index(line[from:], ident)
		if idx < 0 {
			return false
		}
		start := from + idx
		end := start + len(ident)
		if !identifierChar(line, start-1) && !identifierChar(line, end) {
			return true
		}
		from = start + 1
	}
}

// identifierChar reports whether the byte at pos continues an identifier. Out-of-range is false, so
// a match at either end of the line counts as bounded.
func identifierChar(line string, pos int) bool {
	if pos < 0 || pos >= len(line) {
		return false
	}
	c := line[pos]
	return c == '_' || c == '.' || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
}

// headingNamesSection reports whether a markdown heading introduces the queried config section.
//
// Both spellings must match, because the generated reference uses both: a plain section is printed as
// `[providers]` while a map-of-struct section is printed as `[providers.<name>]`, and a nested one as
// `[models.local_chat_host]`. Testing only for "[section]" silently failed every map-of-struct
// section, so a query for providers.url was never resolved section-scoped and returned rows from
// [models] instead -- the model then correctly reported that no `url` row appeared under [providers].
func headingNamesSection(heading, section string) bool {
	return strings.Contains(heading, "["+section+"]") || strings.Contains(heading, "["+section+".")
}
