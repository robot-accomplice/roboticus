// catalog_stable.go — the tool catalog band, built BYTE-STABLE.
//
// Code organization: part of package tools, split from tool_search.go (~500-line cap).
//
// The catalog's cost to a local model is not its size, it is its INSTABILITY. llama.cpp
// prefix-caches an identical prompt prefix (measured ~23x: ~91ms warm against a full
// re-eval, see SearchAndPrune), so a large block that never changes is nearly free after
// the first turn, while a smaller block whose bytes move every turn forces every token after
// it to re-prefill. This file is the one place that decides those bytes.
package tools

import (
	"sort"
	"strings"

	"kopos/internal/textutil"
)

// ToolCatalogDescriptionChars bounds EACH catalog row's description.
//
// The bound is a CONSTANT, deliberately NOT a share of the context budget. A
// budget-derived bound moves the block's bytes whenever the budget moves, which is the
// defect this file exists to remove. Measured on loyd (2026-11-21): the rendered catalog
// sat exactly on the then-current budget/8 cap at BOTH a 6144 and a 12288 input budget
// (3001-3121 chars, then 6247 chars for the same 47 tools), so doubling the context
// window doubled the catalog instead of ending the truncation.
const ToolCatalogDescriptionChars = 140

// StableToolCatalog renders the registry as the catalog band: EVERY registered tool,
// sorted by (Source, Name), each description bounded by ToolCatalogDescriptionChars and
// flattened to one line.
//
// WHY (Source, Name) AND NOT NAME ALONE. A name-only sort is deterministic, but it puts
// every provenance in one namespace, so a tool that arrives at runtime lands wherever its
// name falls. An MCP server that connects mid-session and registers a tool named
// "add_contact" inserts a row near the TOP of the block and moves every byte after it, so
// llama.cpp drops the KV prefix for the whole catalog and everything downstream of it.
// Source is assigned once at registration (registry.go classifyToolSource) and never
// changes, and the volatile sources sort last: built-in, then plugin, then MCP. A server
// connecting or disconnecting now only moves the tail, and the built-in block, which is
// the bulk of the registry and the part an agent uses every turn, keeps its cache.
//
// This is also the answer to "what order do we use when tools are added or removed": the
// order is a pure function of the registry, so no one has to revisit it.
//
// WHY THE FULL REGISTRY AND NOT THE RANKED REMAINDER. The old band was the COMPLEMENT of
// the per-turn native selection, so its membership changed inversely with that selection
// on every turn: measured on loyd, two consecutive turns differed by five tools
// (bash/edit_file/query_table present in one, get_memory_stats/list-subagent-roster in
// the other) and the rows were emitted in query-ranked score order, so even an unchanged
// membership reshuffled. Neither is a property of the registry, so neither can be cached.
// A tool that is also on the native surface now appears in both bands; it is already
// callable, so the duplicate row costs tokens and nothing else, and that is the price of
// a block the KV cache can keep.
func StableToolCatalog(descriptors []*ToolDescriptor) []ToolCatalogEntry {
	ordered := make([]*ToolDescriptor, 0, len(descriptors))
	for _, d := range descriptors {
		if d == nil || strings.TrimSpace(d.Name) == "" {
			continue
		}
		ordered = append(ordered, d)
	}
	// Sort the DESCRIPTORS, not the rendered entries: the entry carries no Source, and
	// adding one to it would put a cache-ordering concern into the type the renderer and
	// the session both hold.
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].Source != ordered[j].Source {
			return ordered[i].Source < ordered[j].Source
		}
		return ordered[i].Name < ordered[j].Name
	})

	entries := make([]ToolCatalogEntry, 0, len(ordered))
	for _, d := range ordered {
		entries = append(entries, ToolCatalogEntry{
			Name: d.Name,
			// One line per tool: the renderer emits "- name: description\n", so an
			// embedded newline would split one tool across two catalog rows.
			Description: textutil.TruncateBytesWithSuffix(
				strings.Join(strings.Fields(d.Description), " "),
				ToolCatalogDescriptionChars, "..."),
		})
	}
	return entries
}
