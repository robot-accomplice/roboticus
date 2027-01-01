package agency

import (
	"context"
	"fmt"
	"hash/fnv"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/textutil"
)

// VaultNote is the typed result the vault provider receives from its search port:
// a note related to an open loop, carried with stdlib types only so the port does
// not leak internal/agent's *ObsidianNote into the decision layer (and so agency
// never imports internal/agent — the daemon wires the concrete vault as the
// adapter, exactly like the relationship/memory source ports).
type VaultNote struct {
	Title   string
	Path    string
	Snippet string
}

// vaultSearch is the narrow, consumer-declared port the vault provider depends on:
// a lexical note search returning typed VaultNote rows. The daemon supplies the
// scanned ObsidianVault as the adapter. It must never receive *sql.Rows, raw SQL,
// or the concrete vault type.
type vaultSearch interface {
	SearchVault(query string, limit int) []VaultNote
}

// openLoopSource is the narrow port supplying the active open loops (unresolved
// questions / plans) the provider relates to vault notes. It reuses the
// ProactiveMemory-style read: the daemon adapts the same AgencyCandidateRepository
// that backs the memory provider, so the open loops are exactly the recent,
// signal-bearing executive working-memory entries (bounded by that query).
type openLoopSource interface {
	OpenLoops(ctx context.Context) ([]core.AgencyMemoryRow, error)
}

// VaultProvider connects a live open loop to a related vault note ("your vault is
// my map"): for each active open loop it queries the vault lexically with the
// loop's salient terms and, when a note matches, emits a READ-ONLY "observe"
// candidate pointing the operator at that note. It NEVER reads note contents into
// anything, edits a note, or auto-writes — it only surfaces the relation. The
// candidate carries no write/external/sensitive intent, so under the default
// always_ask autonomy it is propose-only and the operator decides whether to act.
//
// Matching is SEMANTIC when an embedder is wired (the default in the daemon):
// the lexical vault search is kept as a cheap PRE-FILTER that bounds how many
// notes are embedded, then candidate notes are ranked by embedding cosine to the
// open loop and only those at/above VaultSemanticSimilarityThreshold are
// proposed (catches paraphrase, rejects incidental term overlap). Threading the
// embedder mirrors the skills relevance gate (skills.RelevanceEmbedder). With no
// embedder the provider DEGRADES GRACEFULLY to the original lexical-only match,
// exactly as before. Vault writes/auto-edits remain out of scope (a separate
// ask_for_writes candidate later).
type VaultProvider struct {
	vault    vaultSearch
	loops    openLoopSource
	embedder agencyEmbedder
}

func NewVaultProvider(vault vaultSearch, loops openLoopSource) *VaultProvider {
	return &VaultProvider{vault: vault, loops: loops}
}

// SetEmbedder injects (or clears) the semantic relevance embedder. Wiring it
// after construction lets the daemon activate the semantic tier once the
// embedding client is ready, mirroring skills.Matcher.SetEmbedder and the late
// embedder binding elsewhere. A nil embedder keeps the lexical-only behavior.
func (p *VaultProvider) SetEmbedder(embedder agencyEmbedder) {
	if p == nil {
		return
	}
	p.embedder = embedder
}

func (p *VaultProvider) ProviderName() string {
	return "vault"
}

func (p *VaultProvider) Candidates(ctx context.Context, cfg core.AgencyConfig) ([]CandidateAction, error) {
	// Graceful degradation: a disallowed scope, a nil port (Obsidian disabled — the
	// daemon wires nil), or a nil loop source all yield no candidates and no error.
	if p == nil || p.vault == nil || p.loops == nil || !contains(cfg.AllowedScopes, "vault") {
		return nil, nil
	}

	loops, err := p.loops.OpenLoops(ctx)
	if err != nil {
		return nil, err
	}

	allowWrite := contains(cfg.AllowedActionClasses, ActionClassWriteVaultNote)
	var candidates []CandidateAction
	for _, loop := range loops {
		if len(candidates) >= core.AgencyVaultCandidateLimit {
			break
		}
		for _, note := range p.matchedNotes(ctx, loop) {
			candidates = append(candidates, vaultCandidate(loop, note))
			if len(candidates) >= core.AgencyVaultCandidateLimit {
				break
			}
			if allowWrite {
				candidates = append(candidates, vaultWriteCandidate(loop, note))
				if len(candidates) >= core.AgencyVaultCandidateLimit {
					break
				}
			}
		}
	}
	return candidates, nil
}

// matchedNotes returns the notes to surface for one open loop, capped at
// AgencyVaultNotesPerLoop. The lexical vault search is the cheap PRE-FILTER: it
// gathers the loop's candidate notes (deduped by path) across the loop's salient
// terms — wide enough that a paraphrase note reachable via any salient term is a
// candidate even when its lexical overlap with the loop is low. When an embedder
// is wired, those candidates are RANKED by embedding cosine to the loop and only
// the semantically-relevant ones survive (rejecting incidental term overlap).
// With no embedder (nil, blank loop, or embedding failure) the lexical candidate
// order is kept, capped — identical to the original lexical-only behavior.
func (p *VaultProvider) matchedNotes(ctx context.Context, loop core.AgencyMemoryRow) []VaultNote {
	candidates := p.lexicalCandidates(loop.Content)
	if len(candidates) == 0 {
		return nil
	}
	if ranked, decided := p.semanticRank(ctx, loop.Content, candidates, core.AgencyVaultNotesPerLoop); decided {
		return ranked
	}
	if len(candidates) > core.AgencyVaultNotesPerLoop {
		return candidates[:core.AgencyVaultNotesPerLoop]
	}
	return candidates
}

// lexicalCandidates gathers the pre-filter note set for a loop: the union of
// lexical search hits across the loop's salient terms, deduped by path and order
// preserved (strongest first-mentioned terms first). Per term it fetches up to
// AgencyVaultNotesPerLoop hits so the pool stays bounded but wide enough for the
// semantic ranker to choose among paraphrase candidates.
func (p *VaultProvider) lexicalCandidates(content string) []VaultNote {
	seen := make(map[string]bool)
	var notes []VaultNote
	for _, term := range salientTerms(content) {
		for _, note := range p.vault.SearchVault(term, core.AgencyVaultNotesPerLoop) {
			path := strings.TrimSpace(note.Path)
			if path == "" || seen[path] {
				continue
			}
			seen[path] = true
			notes = append(notes, note)
		}
	}
	return notes
}

func vaultCandidate(loop core.AgencyMemoryRow, note VaultNote) CandidateAction {
	// "observe" is read-only (IsReadOnlyActionClass) AND has a targeted executor
	// (HasExecutor), so the D4 gate does not degrade it: it surfaces honestly. It is
	// a pure surfacing — no write/external/sensitive intent — so under always_ask it
	// is propose-only and it can NEVER read note contents into anything or auto-edit
	// a note.
	return CandidateAction{
		ID:                 fmt.Sprintf("vault-observe-%s-%s", strings.TrimSpace(loop.ID), notePathHash(note.Path)),
		Summary:            fmt.Sprintf("Your note %q relates to your open loop: %s", noteName(note), loopPreview(loop.Content)),
		Scope:              "vault",
		ActionClass:        "observe",
		MinimumAgencyLevel: core.AgencyLevelProactive,
		Risk:               "low",
		EvidenceRefs:       vaultEvidenceRefs(loop, note),
	}
}

// ActionClassWriteVaultNote is the opt-in vault-write action class for
// appending or cross-linking an open loop into a matched vault note (KOP-42).
// It carries RequiresWrite=true so ask_for_writes requires operator confirmation
// and the D4 gate degrades it to propose_only when no targeted executor exists.
const ActionClassWriteVaultNote = "write_vault_note"

func vaultWriteCandidate(loop core.AgencyMemoryRow, note VaultNote) CandidateAction {
	return CandidateAction{
		ID:                 fmt.Sprintf("vault-write-%s-%s", strings.TrimSpace(loop.ID), notePathHash(note.Path)),
		Summary:            fmt.Sprintf("Append/cross-link open loop into note %q: %s", noteName(note), loopPreview(loop.Content)),
		Scope:              "vault",
		ActionClass:        ActionClassWriteVaultNote,
		MinimumAgencyLevel: core.AgencyLevelProactive,
		Risk:               "medium",
		RequiresWrite:      true,
		EvidenceRefs:       vaultEvidenceRefs(loop, note),
	}
}

func vaultEvidenceRefs(loop core.AgencyMemoryRow, note VaultNote) []string {
	refs := []string{
		"vault_note:" + strings.TrimSpace(note.Path),
		"working_memory:" + strings.TrimSpace(loop.ID),
	}
	if et := strings.TrimSpace(loop.EntryType); et != "" {
		refs = append(refs, "entry_type:"+et)
	}
	if t := strings.TrimSpace(note.Title); t != "" {
		refs = append(refs, "note_title:"+t)
	}
	return refs
}

func noteName(note VaultNote) string {
	if t := strings.TrimSpace(note.Title); t != "" {
		return t
	}
	return strings.TrimSpace(note.Path)
}

// notePathHash is a stable, collision-resistant-enough short id for a note path,
// so a (loop, note) candidate has the SAME id every tick — that stability is what
// the agency_decisions exclusion accounting (cooldown / executed-attempt budget /
// parking) keys on, exactly like 'memory-<class>-<id>' and
// 'relationship-observe-<id>'.
func notePathHash(path string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.TrimSpace(path)))
	return fmt.Sprintf("%08x", h.Sum32())
}

func loopPreview(content string) string {
	content = strings.Join(strings.Fields(content), " ")
	const maxPreview = 80
	if len(content) <= maxPreview {
		return content
	}
	return textutil.TruncateBytesWithSuffix(content, maxPreview, "...")
}

// salientTerms extracts the deduplicated, lowercased lexical-search terms from an
// open loop's content: word tokens at least AgencyVaultMinTermLength long, with
// surrounding punctuation stripped. The length floor excludes stop-word-length
// fragments whose substring match against a note would be noise rather than a real
// relation. Order is preserved so the strongest (first-mentioned) terms are tried
// first under the per-loop note cap.
func salientTerms(content string) []string {
	seen := make(map[string]bool)
	var terms []string
	for _, field := range strings.Fields(strings.ToLower(content)) {
		term := strings.TrimFunc(field, func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < '0' || r > '9')
		})
		if len(term) < core.AgencyVaultMinTermLength || seen[term] {
			continue
		}
		seen[term] = true
		terms = append(terms, term)
	}
	return terms
}
