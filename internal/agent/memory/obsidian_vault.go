package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// WriteKnowledgeVault projects knowledge-graph facts into an AGENT-OWNED Obsidian-style
// markdown vault under root: one note per entity, YAML frontmatter, and each entity's
// outgoing relations rendered as [[wikilinks]] to the related entities' notes. It is a
// rebuildable PROJECTION — the knowledge_facts table stays authoritative — so it REBUILDS
// the vault wholesale (removes the *.md it previously generated so a deleted entity does not
// linger). Entity identity uses canonicalEntityKey, so surface-form variants ("The Ledger",
// "ledger") map to ONE note, consistent with the in-memory graph's node identity. Returns
// the number of entity notes written. root must be a dedicated agent-owned directory (e.g.
// <agent workspace>/knowledge-graph) — it treats every *.md there as its own to rewrite.
func WriteKnowledgeVault(root string, facts []GraphFactRow) (int, error) {
	if strings.TrimSpace(root) == "" {
		return 0, fmt.Errorf("knowledge vault: empty root path")
	}

	type edge struct{ relation, objKey string }
	display := map[string]string{}       // canonical key -> first-seen display surface form
	edges := map[string][]edge{}         // canonical key -> deduped outgoing edges
	seen := map[string]map[string]bool{} // per-entity edge dedup

	note := func(key, disp string) {
		if key == "" {
			return
		}
		if _, ok := display[key]; !ok {
			display[key] = disp
		}
	}
	for _, f := range facts {
		subj, obj := strings.TrimSpace(f.Subject), strings.TrimSpace(f.Object)
		if subj == "" || obj == "" {
			continue
		}
		sk, ok := canonicalEntityKey(subj), canonicalEntityKey(obj)
		if sk == "" || ok == "" {
			continue
		}
		note(sk, subj)
		note(ok, obj)
		rel := strings.TrimSpace(f.Relation)
		if rel == "" {
			rel = "related_to"
		}
		if seen[sk] == nil {
			seen[sk] = map[string]bool{}
		}
		sig := rel + "\x00" + ok
		if seen[sk][sig] {
			continue
		}
		seen[sk][sig] = true
		edges[sk] = append(edges[sk], edge{relation: rel, objKey: ok})
	}

	if err := os.MkdirAll(root, 0o755); err != nil {
		return 0, fmt.Errorf("knowledge vault: mkdir %s: %w", root, err)
	}
	if err := removeGeneratedVaultNotes(root); err != nil {
		return 0, err
	}

	keys := make([]string, 0, len(display))
	for k := range display {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	written := 0
	for _, k := range keys {
		var b strings.Builder
		b.WriteString("---\n")
		fmt.Fprintf(&b, "entity: %q\n", display[k])
		b.WriteString("type: knowledge-entity\n")
		b.WriteString("source: knowledge_facts (agent-owned projection; rebuildable)\n")
		b.WriteString("---\n\n")
		fmt.Fprintf(&b, "# %s\n\n", display[k])
		es := edges[k]
		if len(es) == 0 {
			b.WriteString("_No outgoing relations recorded._\n")
		} else {
			b.WriteString("## Relations\n\n")
			sort.Slice(es, func(i, j int) bool {
				if es[i].relation != es[j].relation {
					return es[i].relation < es[j].relation
				}
				return es[i].objKey < es[j].objKey
			})
			for _, e := range es {
				fmt.Fprintf(&b, "- %s [[%s]]\n", e.relation, entityNoteSlug(e.objKey))
			}
		}
		path := filepath.Join(root, entityNoteSlug(k)+".md")
		if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
			return written, fmt.Errorf("knowledge vault: write %s: %w", path, err)
		}
		written++
	}
	return written, nil
}

// entityNoteSlug turns a canonical entity key into a filesystem/Obsidian-safe note base
// name. The wikilink target and the note filename share this slug, so [[slug]] resolves.
func entityNoteSlug(key string) string {
	s := strings.ReplaceAll(key, " ", "-")
	s = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', '#', '^', '[', ']':
			return -1
		}
		return r
	}, s)
	if s == "" {
		s = "entity"
	}
	return s
}

// removeGeneratedVaultNotes clears the *.md notes in an agent-owned vault dir before a
// wholesale rebuild, so entities that no longer exist do not leave stale notes behind.
func removeGeneratedVaultNotes(root string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			_ = os.Remove(filepath.Join(root, e.Name()))
		}
	}
	return nil
}
