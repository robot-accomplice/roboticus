package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
)

// PromptSectionInventory is one Markdown section header found in the assembled
// system prompt, with how many times it occurs and the total char length of its
// bodies. A duplicated section (the failure this instrumentation exists to make
// RCA-able from recorded state) shows Count > 1: e.g. a confabulated
// "Tool Use ×6" duplication claim is provable false when "## Tool Use" reports
// Count == 1, or provable true when it reports Count == 6.
type PromptSectionInventory struct {
	// Header is the verbatim header line including its "## "/"### " marker prefix
	// (e.g. "## Tool Use", "### Skill 1"), so level and title are both preserved.
	Header string `json:"header"`
	// Level is the heading depth (2 for "## ", 3 for "### ", etc.).
	Level int `json:"level"`
	// Count is how many times this exact header line appears. Count > 1 is the
	// section-duplication signal.
	Count int `json:"count"`
	// Chars is the total length of the section bodies (header line excluded)
	// across every occurrence — the per-section contribution to prompt bloat.
	Chars int `json:"chars"`
}

// PromptInventory is the per-turn, bounded RCA artifact for the assembled,
// model-facing system prompt: the ordered section inventory plus a total length
// and a content hash. It deliberately carries NO full prompt text by default —
// the inventory + length + hash settle duplication/bloat/drift questions from
// recorded state without persisting the per-turn [BOUNDARY:<hex>] nonces. The
// optional full text (gated, sanitized) is attached separately by the caller.
type PromptInventory struct {
	// Sections are the prompt's section headers in first-appearance order, each
	// with its occurrence count and char length.
	Sections []PromptSectionInventory `json:"sections"`
	// TotalChars is the length of the whole assembled prompt (after boundary
	// markers are stripped, so it is stable turn-to-turn for an unchanged prompt
	// even though each turn's nonce differs).
	TotalChars int `json:"total_chars"`
	// SHA256 is the hex SHA-256 of the boundary-stripped assembled prompt.
	// Equal hashes across turns prove the prompt did not drift; a changed hash
	// localizes drift to a specific turn.
	SHA256 string `json:"sha256"`
	// SectionCount is len(Sections) (distinct headers); a convenience for readers
	// that scan the summary without walking the section list.
	SectionCount int `json:"section_count"`
	// DuplicateHeaders lists the headers whose Count > 1, surfacing the
	// duplication answer at the top level without re-scanning Sections.
	DuplicateHeaders []string `json:"duplicate_headers,omitempty"`
}

// BuildPromptInventory parses the assembled system prompt into the bounded RCA
// artifact. Boundary markers are stripped FIRST (via StripBoundaryMarkers) so
// the recorded length/hash are stable across turns and no cryptographic nonce is
// ever written into the inventory. Headers are recognized as Markdown ATX
// headings ("## ", "### ", ...) at the start of a line; the body of a section is
// everything up to the next header of any level.
func BuildPromptInventory(systemPrompt string) PromptInventory {
	stripped := StripBoundaryMarkers(systemPrompt)

	sum := sha256.Sum256([]byte(stripped))
	inv := PromptInventory{
		TotalChars: len(stripped),
		SHA256:     hex.EncodeToString(sum[:]),
	}

	// order preserves first-appearance order; idx maps a header line to its
	// position in `sections` so repeat occurrences accumulate onto one entry.
	var order []string
	idx := make(map[string]int)
	var sections []PromptSectionInventory

	lines := strings.Split(stripped, "\n")
	current := -1 // index into sections of the section a body line belongs to
	for _, line := range lines {
		if level, header, ok := parseATXHeader(line); ok {
			pos, seen := idx[header]
			if !seen {
				pos = len(sections)
				idx[header] = pos
				order = append(order, header)
				sections = append(sections, PromptSectionInventory{
					Header: header,
					Level:  level,
				})
			}
			sections[pos].Count++
			current = pos
			continue
		}
		if current >= 0 {
			// +1 accounts for the newline that joined this body line to the
			// section, so the char accounting is not silently lossy.
			sections[current].Chars += len(line) + 1
		}
	}

	inv.Sections = sections
	inv.SectionCount = len(sections)
	_ = order // order is implicit in `sections`; kept explicit above for clarity.

	for _, s := range sections {
		if s.Count > 1 {
			inv.DuplicateHeaders = append(inv.DuplicateHeaders, s.Header)
		}
	}
	sort.Strings(inv.DuplicateHeaders)

	return inv
}

// parseATXHeader recognizes a Markdown ATX heading line ("## Heading"). It
// returns the heading level (count of leading '#'), the trimmed header line
// (marker prefix preserved, e.g. "## Heading"), and ok. Only level >= 2 headers
// are treated as section headers — the assembled prompt uses "## "/"### " for
// sections; a leading "# " (level 1) is not used as a section marker and a bare
// "#" line is not a heading. Trailing whitespace is trimmed so two otherwise
// identical headers are not split by an incidental trailing space.
func parseATXHeader(line string) (int, string, bool) {
	trimmed := strings.TrimRight(line, " \t")
	level := 0
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	if level < 2 {
		return 0, "", false
	}
	// A real ATX heading requires a space after the '#' run ("## X", not "##X").
	if level >= len(trimmed) || trimmed[level] != ' ' {
		return 0, "", false
	}
	return level, trimmed, true
}

// PromptInventoryDetails renders the inventory as the details map for a
// diagnostics event. Sections are flattened to per-header sub-maps so the
// recorded JSON is directly greppable ("## Tool Use" -> count) without a custom
// reader. The full prompt text is NOT included here — callers attach it
// separately behind the explicit full-text gate.
func PromptInventoryDetails(inv PromptInventory) map[string]any {
	sections := make([]map[string]any, 0, len(inv.Sections))
	for _, s := range inv.Sections {
		sections = append(sections, map[string]any{
			"header": s.Header,
			"level":  s.Level,
			"count":  s.Count,
			"chars":  s.Chars,
		})
	}
	details := map[string]any{
		"total_chars":   inv.TotalChars,
		"sha256":        inv.SHA256,
		"section_count": inv.SectionCount,
		"sections":      sections,
	}
	if len(inv.DuplicateHeaders) > 0 {
		details["duplicate_headers"] = inv.DuplicateHeaders
	}
	return details
}
