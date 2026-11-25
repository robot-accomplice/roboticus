package skills

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/rs/zerolog/log"
	"gopkg.in/yaml.v3"

	"kopos/internal/core"
)

// Type distinguishes between structured and instruction skills.
type Type int

const (
	Structured  Type = iota // TOML manifest with schema
	Instruction             // Markdown with YAML frontmatter
)

// Trigger defines when a skill should auto-activate.
type Trigger struct {
	Keywords []string `yaml:"keywords" json:"keywords"`
}

// UnmarshalYAML accepts BOTH the natural shorthand `triggers: [a, b]` (a sequence
// of keyword strings) AND the explicit `triggers: {keywords: [a, b]}` form. Skill
// authors (and a whole shipped pack) write the list form; without this the loader
// silently dropped those skills (yaml: cannot unmarshal !!seq into skills.Trigger).
func (t *Trigger) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.SequenceNode {
		var kws []string
		if err := value.Decode(&kws); err != nil {
			return err
		}
		t.Keywords = kws
		return nil
	}
	type triggerAlias Trigger
	var a triggerAlias
	if err := value.Decode(&a); err != nil {
		return err
	}
	*t = Trigger(a)
	return nil
}

// ToolChainStep defines a single tool invocation within a structured skill.
type ToolChainStep struct {
	ToolName string            `yaml:"tool" json:"tool"`
	Params   map[string]string `yaml:"params" json:"params"`
}

// Manifest holds metadata for a structured skill (from TOML/YAML frontmatter).
type Manifest struct {
	Name        string          `yaml:"name" json:"name"`
	Description string          `yaml:"description" json:"description"`
	Version     string          `yaml:"version" json:"version"`
	Author      string          `yaml:"author" json:"author"`
	Triggers    Trigger         `yaml:"triggers" json:"triggers"`
	PairedTool  string          `yaml:"paired_tool" json:"paired_tool"`
	Priority    int             `yaml:"priority" json:"priority"`
	ToolChain   []ToolChainStep `yaml:"tool_chain" json:"tool_chain"`
	// CLIAllowlist names the bare CLI binaries this skill permits the scoped_cli
	// runner to execute when enabled (F19). Bare names only (cargo, rustc); the
	// runner rejects absolute paths and path separators.
	CLIAllowlist []string `yaml:"cli_allowlist" json:"cli_allowlist"`
	// RequiresFeature names an app feature (declared by the app manifest's [[settings]]). While any
	// required setting of that feature is unset, the daemon does not load this skill.
	RequiresFeature string `yaml:"requires_feature" json:"requires_feature,omitempty"`
}

// Skill wraps a loaded skill with its hash for change detection.
type Skill struct {
	Type       Type
	Manifest   Manifest
	Body       string // instruction body (markdown) or empty for structured
	Hash       string // SHA-256 of source file
	SourcePath string
}

// Name returns the skill's name.
func (s *Skill) Name() string { return s.Manifest.Name }

// Triggers returns the activation keywords.
func (s *Skill) Triggers() []string { return s.Manifest.Triggers.Keywords }

// Loader discovers and loads skills from a directory.
type Loader struct{}

// NewLoader creates a skill loader.
func NewLoader() *Loader {
	return &Loader{}
}

// LoadFromDir recursively loads .md and .toml skill files from a directory.
// Subdirectory failures are logged but don't abort the overall load.
func (sl *Loader) LoadFromDir(dir string) []*Skill {
	var skills []*Skill

	entries, err := os.ReadDir(dir)
	if err != nil {
		log.Warn().Err(err).Str("dir", dir).Msg("failed to read skills directory")
		return nil
	}

	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if entry.IsDir() {
			// Recurse into subdirectories.
			sub := sl.LoadFromDir(path)
			skills = append(skills, sub...)
			continue
		}

		skill, err := sl.loadFile(path)
		if err != nil {
			log.Debug().Err(err).Str("path", path).Msg("skipping file")
			continue
		}
		skills = append(skills, skill)
	}
	return skills
}

// LoadFromPaths loads a list of concrete skill files, skipping invalid or
// missing entries without aborting the entire batch.
func (sl *Loader) LoadFromPaths(paths []string) []*Skill {
	var skills []*Skill
	seen := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		path := strings.TrimSpace(raw)
		if path == "" {
			continue
		}
		if _, dup := seen[path]; dup {
			continue
		}
		seen[path] = struct{}{}

		skill, err := sl.loadFile(path)
		if err != nil {
			log.Debug().Err(err).Str("path", path).Msg("skipping skill path")
			continue
		}
		skills = append(skills, skill)
	}
	return skills
}

// loadFile loads a single skill file.
func (sl *Loader) loadFile(path string) (*Skill, error) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".md":
		return sl.loadInstruction(path)
	case ".toml", ".yaml", ".yml":
		return sl.loadStructured(path)
	default:
		return nil, fmt.Errorf("unsupported skill format: %s", ext)
	}
}

// Validate parses a skill definition exactly as the loader does and additionally
// enforces required fields, returning a descriptive error when the definition is
// unsound. The mechanic uses this to surface broken skills the loader would
// otherwise SILENTLY SKIP at load time, so an operator never learns they're broken.
func Validate(path string) error {
	sk, err := NewLoader().loadFile(path)
	if err != nil {
		return err
	}
	if strings.TrimSpace(sk.Manifest.Name) == "" {
		return fmt.Errorf("missing required field: name")
	}
	if sk.Type == Instruction && strings.TrimSpace(sk.Manifest.Description) == "" {
		return fmt.Errorf("missing required field: description")
	}
	return nil
}

// loadInstruction parses a markdown file with YAML frontmatter.
func (sl *Loader) loadInstruction(path string) (*Skill, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseInstruction(data, path)
}

// parseInstruction parses instruction-skill bytes (markdown + YAML frontmatter) into a Skill. Shared
// by the file loader and the embedded builtin-skill loader so both honor the exact same frontmatter,
// body, hashing, and default-priority rules. sourcePath is recorded on the Skill for diagnostics (a
// filesystem path for dir skills, a "builtin:<name>" marker for embedded ones).
func parseInstruction(data []byte, sourcePath string) (*Skill, error) {
	content := string(data)
	hash := fmt.Sprintf("%x", sha256.Sum256(data))

	// Parse YAML frontmatter between --- delimiters.
	if !strings.HasPrefix(content, "---") {
		return nil, fmt.Errorf("no frontmatter in %s", sourcePath)
	}

	end := strings.Index(content[3:], "---")
	if end < 0 {
		return nil, fmt.Errorf("unclosed frontmatter in %s", sourcePath)
	}

	frontmatter := content[3 : end+3]
	body := strings.TrimSpace(content[end+6:])

	var manifest Manifest
	if err := yaml.Unmarshal([]byte(frontmatter), &manifest); err != nil {
		return nil, fmt.Errorf("invalid frontmatter in %s: %w", sourcePath, err)
	}

	if manifest.Priority == 0 {
		manifest.Priority = 5
	}

	return &Skill{
		Type:       Instruction,
		Manifest:   manifest,
		Body:       body,
		Hash:       hash,
		SourcePath: sourcePath,
	}, nil
}

// loadStructured parses a TOML/YAML manifest file.
func (sl *Loader) loadStructured(path string) (*Skill, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	hash := fmt.Sprintf("%x", sha256.Sum256(data))

	var manifest Manifest
	if err := yaml.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("invalid manifest in %s: %w", path, err)
	}

	return &Skill{
		Type:       Structured,
		Manifest:   manifest,
		Hash:       hash,
		SourcePath: path,
	}, nil
}

// HashSkillContent returns the hex-encoded SHA-256 hash of the given content.
// Used for change detection and cache invalidation.
func HashSkillContent(content []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(content))
}

// LoadedSkillKind distinguishes the two dual-format skill representations.
type LoadedSkillKind int

const (
	LoadedSkillStructured  LoadedSkillKind = iota // TOML/YAML manifest with tool chain
	LoadedSkillInstruction                        // Markdown with frontmatter
)

// LoadedSkill wraps a skill with its source format, core types, and content hash.
// Supports dual-format loading: structured manifests (core.SkillManifest) and
// instruction skills (core.InstructionSkill).
type LoadedSkill struct {
	Kind        LoadedSkillKind
	Structured  *core.SkillManifest
	Instruction *core.InstructionSkill
	Hash        string
	Path        string
}

// LoadRecursive walks one or more directories (e.g. learned/, custom/) and
// returns all skills found. Subdirectory failures are logged but don't abort.
func LoadRecursive(dirs ...string) []*Skill {
	loader := NewLoader()
	var all []*Skill
	for _, dir := range dirs {
		skills := loader.LoadFromDir(dir)
		all = append(all, skills...)
	}
	return all
}

// Matcher matches user input against loaded skill triggers.
//
// Activation is two-layered: a cheap LEXICAL pre-filter (skillRelevant) narrows
// to genuinely keyword-relevant candidates, and — when an embedder is injected —
// a SEMANTIC confirmation gate (semanticallyRelevant) requires the turn to be
// topically about the candidate's description above a calibrated cosine
// threshold. With no embedder the semantic layer is skipped and behavior is the
// pure lexical result (graceful degradation for embedder-less contexts/tests).
type Matcher struct {
	skills   []*Skill
	embedder RelevanceEmbedder
	// descVecs caches each skill description's embedding (static text) so only
	// the per-turn embedding is computed on the hot path. Guarded by the
	// single-goroutine match path; not concurrency-shared.
	descVecs map[string][]float32
}

// NewMatcher creates a matcher from pre-loaded skills with no embedder; it
// activates on the lexical gate alone (used by tests and embedder-less paths).
func NewMatcher(skills []*Skill) *Matcher {
	return &Matcher{skills: skills}
}

// NewSemanticMatcher creates a matcher whose activation is gated by both the
// lexical pre-filter and embedding-semantic confirmation. A nil embedder is
// allowed and degrades to lexical-only.
func NewSemanticMatcher(skills []*Skill, embedder RelevanceEmbedder) *Matcher {
	return &Matcher{skills: skills, embedder: embedder}
}

// SetSkills replaces the loaded skill set (used by hot-reload). The
// description-embedding cache is dropped because the skill set (and thus its
// descriptions) changed.
func (sm *Matcher) SetSkills(skills []*Skill) {
	sm.skills = skills
	sm.descVecs = nil
}

// SetEmbedder injects (or clears) the semantic relevance embedder. Wiring it
// after construction lets the daemon activate the semantic tier once the
// embedding client is ready (mirroring the late embedder binding elsewhere).
func (sm *Matcher) SetEmbedder(embedder RelevanceEmbedder) {
	sm.embedder = embedder
}

// minDistinctTriggerHits is the number of distinct trigger keywords a turn must
// contain (as whole words) for a skill to activate when none of the individually
// sufficient signals (skill name, or a distinctive multi-word/uncommon trigger)
// are present. A single common-word trigger ("fetch", "url", ...) is below this
// floor on its own, which is what closes the ghola Iran regression: "fetch up to
// date headlines on Iran" carried exactly one common-word hit ("fetch") and must
// NOT activate ghola. The bar is lexical (not semantic) because the matcher runs
// at the skills-package boundary with no embedder wired at match time; a semantic
// gate would require threading the embedder into this package (import-cycle /
// availability risk). Whole-word + name/distinctive/2+-hit relevance is the
// documented floor.
const minDistinctTriggerHits = 2

// commonTriggerWords are high-frequency English words that appear in many
// ordinary requests and therefore carry no domain signal on their own. A skill
// whose only matched trigger is one of these does not activate. They remain
// useful as corroborating hits (two of them, or one alongside the skill name /
// a distinctive trigger, still activates).
var commonTriggerWords = map[string]struct{}{
	"fetch": {}, "url": {}, "http": {}, "https": {}, "api": {}, "rest": {},
	"get": {}, "post": {}, "put": {}, "delete": {}, "request": {},
	"download": {}, "upload": {}, "endpoint": {}, "send": {}, "call": {},
	"run": {}, "use": {}, "open": {}, "read": {}, "write": {}, "file": {},
	"data": {}, "web": {}, "search": {}, "find": {}, "list": {}, "show": {},
}

// Match finds the highest-priority skill that is GENUINELY relevant to the
// content. Returns nil if no skill matches.
//
// Relevance gating (replaces the former bare-substring keyword test that let a
// single common word activate an unrelated skill): a skill activates when the
// turn, as whole words, shows real domain relevance:
//   - the skill NAME is present (unambiguous request for that skill), OR
//   - a DISTINCTIVE trigger is present (a multi-word phrase, or a single word
//     that is not in commonTriggerWords), OR
//   - at least minDistinctTriggerHits distinct trigger keywords are present.
//
// A lone common-word trigger is insufficient.
func (sm *Matcher) Match(content string) *Skill {
	return sm.MatchContext(context.Background(), content)
}

// MatchContext is Match with a caller context for the semantic gate's embedding
// calls. It applies the lexical pre-filter first, then — for each lexically
// qualified candidate, in priority order — the semantic confirmation gate, and
// returns the highest-priority candidate that activates.
//
// Layering (semantic is ADDED to, not a replacement of, the lexical floor):
//   - skillRelevant must pass first (cheap; only then is anything embedded).
//   - If an embedder is wired AND the semantic gate can run for the candidate,
//     the candidate activates only when cosine(turn, description) clears
//     SkillActivationSimilarityThreshold. This both catches paraphrases the
//     lexical gate would pass and rejects incidental keyword hits that are not
//     topically about the skill.
//   - If the semantic gate cannot run (nil embedder, blank description/turn, or
//     an embedding error), the candidate keeps its lexical pass — graceful
//     degradation to the prior behavior.
func (sm *Matcher) MatchContext(ctx context.Context, content string) *Skill {
	words := tokenizeWords(content)

	var best *Skill
	for _, skill := range sm.skills {
		if !skillRelevant(skill, words) {
			continue
		}
		if decided, activate := sm.semanticallyRelevant(ctx, skill, content); decided && !activate {
			// Semantic gate ran and rejected: a lexically-incidental hit that is
			// not topically about this skill. Do not activate it.
			continue
		}
		if best == nil || skill.Manifest.Priority > best.Manifest.Priority {
			best = skill
		}
	}
	return best
}

// skillRelevant applies the relevance gate for a single skill against the
// turn's whole-word token set.
//
// Triggers and the skill name are tokenized the same way as the turn, so a
// multi-token trigger (a phrase like "do echo", or a hyphenated identifier like
// "fresh-skill") is treated as a DISTINCTIVE phrase: when all its tokens are
// present in the turn it is a sufficient hit on its own. A single-token trigger
// is sufficient alone only when it is not a common word; common single words
// only corroborate (need minDistinctTriggerHits of them).
func skillRelevant(skill *Skill, words map[string]struct{}) bool {
	// Skill name present (all its tokens) — unambiguous request for the skill.
	if nameTokens := splitToTokens(skill.Name()); len(nameTokens) > 0 && allPresent(nameTokens, words) {
		return true
	}

	distinctHits := 0
	for _, kw := range skill.Triggers() {
		tokens := splitToTokens(kw)
		if len(tokens) == 0 {
			continue
		}
		// Multi-token trigger: a distinctive phrase. All tokens present = hit.
		if len(tokens) > 1 {
			if allPresent(tokens, words) {
				return true
			}
			continue
		}
		tok := tokens[0]
		if _, present := words[tok]; !present {
			continue
		}
		// A distinctive (non-common) single-word trigger is sufficient alone.
		if _, common := commonTriggerWords[tok]; !common {
			return true
		}
		distinctHits++
	}
	return distinctHits >= minDistinctTriggerHits
}

// allPresent reports whether every token is present in the turn's word set.
func allPresent(tokens []string, words map[string]struct{}) bool {
	for _, tok := range tokens {
		if _, ok := words[tok]; !ok {
			return false
		}
	}
	return true
}

// splitToTokens lowercases a trigger/name and splits it into alphanumeric
// tokens, matching the turn tokenizer so hyphenated identifiers and multi-word
// phrases compare token-for-token.
func splitToTokens(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
}

// tokenizeWords lowercases content and splits it into a set of whole words,
// stripping surrounding punctuation so "forecast?" matches the "forecast"
// trigger but "ngholar" does not match "ghola".
func tokenizeWords(content string) map[string]struct{} {
	fields := splitToTokens(content)
	words := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		words[f] = struct{}{}
	}
	return words
}
