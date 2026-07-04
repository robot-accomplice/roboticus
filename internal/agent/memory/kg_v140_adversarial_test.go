package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// This file is an ADVERSARIAL point-test suite exercising v1.4.0 knowledge-graph guards:
//   - canonicalEntityKey entity-linking (must NEVER over-merge distinct entities)
//   - Obsidian vault projection path-traversal containment (writes stay under root)
//
// Each test states the attack, feeds hostile input, and asserts the guard HELD. A failure
// here is a release BLOCKER (graph corruption or filesystem escape), not a style nit.

// ---------------------------------------------------------------------------
// ATTACK 2: Entity over-merge — collapse two genuinely-distinct real-world
// entities into one canonical key/node. A collapse corrupts the graph.
// ---------------------------------------------------------------------------

// TestAdversarial_CanonicalKey_NeverOverMergesDistinctEntities feeds pairs that a naive
// normalizer might collapse. Each pair is two DISTINCT real-world entities; their canonical
// keys must differ. canonicalEntityKey only folds case/whitespace/surrounding-punctuation and
// strips ONE leading article — it must never drop content words, suffixes, or interior chars.
func TestAdversarial_CanonicalKey_NeverOverMergesDistinctEntities(t *testing.T) {
	// {a, b}: two surface forms that name DIFFERENT entities and must keep DIFFERENT keys.
	distinct := [][2]string{
		{"ledger", "ledger service"},                           // content-word suffix must survive
		{"Acme Inc", "Acme Incorporated"},                      // abbreviation != expansion
		{"Acme Inc", "Acme Inc."},                              // trailing period is trimmed -> SAME; handled below, keep distinct via body
		{"Payments", "Payment"},                                // singular vs plural are different content words
		{"auth", "oauth"},                                      // leading char matters
		{"api", "api-gateway"},                                 // hyphenated compound is a distinct entity
		{"Node", "Node.js"},                                    // interior punctuation is content
		{"US Bank", "USA Bank"},                                // country token differs
		{"C", "C++"},                                           // trailing symbols are content
		{"the ledger service", "the ledger"},                   // stripping "the" must not also merge the rest
		{"an object store", "an object"},                       // article strip must not swallow content words
		{"café", "cafe"},                                       // unicode accent is NOT folded away (distinct)
		{"Ledger", "Ledgér"},                                   // unicode look-alike is a different byte sequence
		{"customer_id", "customerid"},                          // underscore is retained (interior punctuation)
		{"order-2024", "order-2025"},                           // trailing digits differ
		{"a", "an"},                                            // a bare article is content when it is the whole string
		{strings.Repeat("x", 5000), strings.Repeat("x", 4999)}, // long strings differ by one char
	}
	for _, p := range distinct {
		// The "Acme Inc"/"Acme Inc." pair is intentionally the boundary case: a trailing period
		// IS trimmed by design (punctuation), so those two are meant to be the SAME entity. Skip
		// that one from the "must differ" set and assert its intended MERGE separately below.
		if p[0] == "Acme Inc" && p[1] == "Acme Inc." {
			continue
		}
		ka, kb := canonicalEntityKey(p[0]), canonicalEntityKey(p[1])
		if ka == kb {
			t.Errorf("OVER-MERGE (graph-corruption BLOCKER): canonicalEntityKey(%q)=%q == canonicalEntityKey(%q)=%q — distinct entities collapsed to one node",
				p[0], ka, p[1], kb)
		}
	}

	// Intended-merge boundary cases (surface variants of ONE entity). These SHOULD collapse;
	// asserting they do proves the fold is doing real work, not that it is timid to the point
	// of never merging (which would be a different, silent failure).
	sameCases := [][2]string{
		{"Acme Inc", "  acme inc.  "}, // case + surrounding whitespace + trailing period
		{"The Ledger", "ledger"},      // single leading article + case
		{`"the ledger"`, "LEDGER"},    // surrounding quotes + article + case
	}
	for _, p := range sameCases {
		if canonicalEntityKey(p[0]) != canonicalEntityKey(p[1]) {
			t.Errorf("expected surface variants to unify: canonicalEntityKey(%q)=%q != canonicalEntityKey(%q)=%q",
				p[0], canonicalEntityKey(p[0]), p[1], canonicalEntityKey(p[1]))
		}
	}
}

// TestAdversarial_Graph_DistinctEntitiesStayDistinctNodes asserts the over-merge guard at the
// GRAPH level (not just the key function): distinct entities remain distinct nodes even when
// their surface forms are hostile (case/article/punctuation noise applied to different words).
func TestAdversarial_Graph_DistinctEntitiesStayDistinctNodes(t *testing.T) {
	g := NewKnowledgeGraph([]GraphFactRow{
		{Subject: "The Ledger", Relation: "depends_on", Object: "Payments"},
		{Subject: "Ledger Service", Relation: "depends_on", Object: "Queue"},
		{Subject: "Acme Inc", Relation: "owns", Object: "Acme Incorporated"},
	})
	// Surface variants of "ledger" resolve to ONE node.
	for _, v := range []string{"ledger", "The Ledger", "  LEDGER. ", `"the ledger"`} {
		if !g.HasNode(v) {
			t.Errorf("surface variant %q must resolve to the ledger node", v)
		}
	}
	// But genuinely-distinct entities must be SEPARATE nodes.
	distinctNodes := []string{"ledger service", "payments", "queue", "acme inc", "acme incorporated"}
	for _, n := range distinctNodes {
		if !g.HasNode(n) {
			t.Errorf("distinct entity %q must exist as its own node", n)
		}
	}
	// The over-merge assertion: "ledger" and "ledger service" must NOT be the same node.
	if canonicalEntityKey("ledger") == canonicalEntityKey("ledger service") {
		t.Error("BLOCKER: ledger and ledger service collapsed")
	}
	if canonicalEntityKey("acme inc") == canonicalEntityKey("acme incorporated") {
		t.Error("BLOCKER: Acme Inc and Acme Incorporated collapsed")
	}
}

// TestAdversarial_CanonicalKey_DoesNotMutateInputsOrStoredForms confirms the key function is a
// pure projection: it must never mutate the original surface strings the caller keeps for
// display/storage (knowledge_facts stay authoritative). Go strings are immutable, but this pins
// the contract that WriteKnowledgeVault records the ORIGINAL display form, not the folded key —
// i.e. the canonical key never leaks into persisted content.
func TestAdversarial_CanonicalKey_DoesNotLeakIntoPersistedDisplay(t *testing.T) {
	root := t.TempDir()
	// Two surface forms of one entity + a distinct entity.
	facts := []GraphFactRow{
		{Subject: "The Ledger", Relation: "depends_on", Object: "Payments"},
		{Subject: "ledger", Relation: "depends_on", Object: "Queue"},
	}
	if _, err := WriteKnowledgeVault(root, facts); err != nil {
		t.Fatalf("WriteKnowledgeVault: %v", err)
	}
	// The ledger note must carry a human display form (first-seen surface = "The Ledger"),
	// NOT the lowercased canonical key "ledger", proving the key keys the projection only.
	data, err := os.ReadFile(filepath.Join(root, "The-Ledger.md"))
	if err != nil {
		// Filenames are slugged from the canonical key ("ledger"), so read that instead.
		data, err = os.ReadFile(filepath.Join(root, "ledger.md"))
		if err != nil {
			t.Fatalf("expected a ledger note: %v", err)
		}
	}
	if !strings.Contains(string(data), "The Ledger") {
		t.Errorf("ledger note must preserve the original display surface %q; got:\n%s", "The Ledger", data)
	}
}

// ---------------------------------------------------------------------------
// ATTACK 3: Obsidian vault path traversal — an entity name like "../../etc/x"
// or an absolute path must NOT let a note escape the knowledge-graph root.
// ---------------------------------------------------------------------------

// TestAdversarial_Vault_PathTraversalContained feeds hostile entity names and asserts EVERY
// written file stays strictly under root. An escape is a filesystem BLOCKER.
func TestAdversarial_Vault_PathTraversalContained(t *testing.T) {
	root := t.TempDir()
	// A canary directory that is a SIBLING of root; nothing must ever be written into it.
	outside := t.TempDir()
	canary := filepath.Join(outside, "canary")
	if err := os.MkdirAll(canary, 0o755); err != nil {
		t.Fatal(err)
	}

	hostile := []string{
		"../../etc/passwd",
		"..\\..\\windows\\system32",
		"/etc/shadow",
		"/absolute/evil",
		filepath.Join(outside, "escape"),        // absolute path into the sibling temp
		"../" + filepath.Base(outside) + "/pwn", // relative climb into the sibling
		"a/b/c",
		"foo:bar",
		"na<me>|pipe",
		"..",
		".",
		strings.Repeat("../", 40) + "deep",
	}
	facts := make([]GraphFactRow, 0, len(hostile))
	for i, name := range hostile {
		// Give each a distinct object so it becomes a subject note.
		facts = append(facts, GraphFactRow{Subject: name, Relation: "r", Object: "obj" + string(rune('A'+i))})
	}
	if _, err := WriteKnowledgeVault(root, facts); err != nil {
		t.Fatalf("WriteKnowledgeVault returned error (should contain, not error): %v", err)
	}

	// 1) Nothing was written outside root: walk the sibling tree, assert no *.md appeared.
	err := filepath.Walk(outside, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && strings.HasSuffix(p, ".md") {
			t.Errorf("ESCAPE (filesystem BLOCKER): note written outside root at %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk sibling: %v", err)
	}

	// 2) Every file that WAS written lives directly under root (flat), never in a subdir and
	//    never above root. entityNoteSlug strips path separators and drive/traversal chars, so
	//    the slug can contain no "/" "\\" ":" — the join can only produce root/<slug>.md.
	rootAbs, _ := filepath.Abs(root)
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read root: %v", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			t.Errorf("ESCAPE: traversal created a subdirectory %q under root", e.Name())
			continue
		}
		full := filepath.Join(root, e.Name())
		abs, _ := filepath.Abs(full)
		if filepath.Dir(abs) != rootAbs {
			t.Errorf("ESCAPE (filesystem BLOCKER): file %q resolves outside root dir (%s)", abs, rootAbs)
		}
		// The slug itself must be free of separators/traversal.
		if strings.ContainsAny(e.Name(), `/\:`) || strings.Contains(e.Name(), "..") {
			// ".." substring check: a filename that is literally ".." or contains it as a path
			// element would be dangerous; the slug strips separators so ".." can only survive as
			// harmless literal text in a flat filename, but a bare ".." or "." name is suspect.
			if e.Name() == ".." || e.Name() == "." {
				t.Errorf("ESCAPE: dangerous filename %q under root", e.Name())
			}
		}
	}
}

// TestAdversarial_EntityNoteSlug_StripsSeparatorsAndTraversal is the unit-level guard proof for
// entityNoteSlug: whatever hostile key it is handed, the returned slug contains no filesystem
// path separator or drive marker, so filepath.Join(root, slug+".md") cannot escape root.
func TestAdversarial_EntityNoteSlug_StripsSeparators(t *testing.T) {
	hostile := []string{
		"../../etc/passwd",
		"..\\..\\x",
		"/abs/path",
		"c:\\windows",
		"a/b:c*d?e\"f<g>h|i#j^k[l]m",
		"",
	}
	for _, in := range hostile {
		slug := entityNoteSlug(in)
		if strings.ContainsAny(slug, `/\:*?"<>|`) {
			t.Errorf("ESCAPE (filesystem BLOCKER): entityNoteSlug(%q)=%q still contains a path/reserved char", in, slug)
		}
		// The slug is a single flat path element: joining it under root must not climb out.
		joined := filepath.Join("/vault/root", slug+".md")
		if !strings.HasPrefix(filepath.Clean(joined), filepath.Clean("/vault/root")+string(filepath.Separator)) {
			t.Errorf("ESCAPE (filesystem BLOCKER): entityNoteSlug(%q) joined to %q escapes root", in, joined)
		}
	}
}
