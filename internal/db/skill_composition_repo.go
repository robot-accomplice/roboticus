package db

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"roboticus/internal/core"
)

var skillNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{1,127}$`)

type SkillCompositionStep struct {
	ToolName string          `json:"tool_name"`
	Params   json.RawMessage `json:"params,omitempty"`
}

type SkillCompositionSpec struct {
	ID              string                 `json:"id"`
	Name            string                 `json:"name"`
	Kind            string                 `json:"kind"`
	Description     string                 `json:"description,omitempty"`
	Content         string                 `json:"content,omitempty"`
	Triggers        []string               `json:"triggers,omitempty"`
	Priority        int                    `json:"priority"`
	ToolChain       []SkillCompositionStep `json:"tool_chain,omitempty"`
	PolicyOverrides json.RawMessage        `json:"policy_overrides,omitempty"`
	ScriptPath      string                 `json:"script_path,omitempty"`
	RiskLevel       string                 `json:"risk_level"`
	Enabled         bool                   `json:"enabled"`
	Version         string                 `json:"version"`
	Author          string                 `json:"author"`
	RegistrySource  string                 `json:"registry_source"`
	SourcePath      string                 `json:"source_path"`
	ContentHash     string                 `json:"content_hash"`
}

type SkillCompositionRepository struct {
	store     Querier
	skillsDir string
	skills    *SkillsRepository
}

func NewSkillCompositionRepository(store Querier, skillsDir string) *SkillCompositionRepository {
	if strings.TrimSpace(skillsDir) == "" {
		skillsDir = filepath.Join(core.ConfigDir(), "skills")
	}
	return &SkillCompositionRepository{
		store:     store,
		skillsDir: skillsDir,
		skills:    NewSkillsRepository(store),
	}
}

// grants reads the operator grant trail for a skill cli_allowlist. It is built per call rather than
// held on the struct so the repository keeps one store field, which is what the constructor is given.
func (r *SkillCompositionRepository) grants() *SkillCLIGrantRepository {
	return NewSkillCLIGrantRepository(r.store)
}

func (r *SkillCompositionRepository) GetByName(ctx context.Context, name string) (*SkillCompositionSpec, error) {
	row, err := r.skills.GetByName(ctx, strings.TrimSpace(name))
	if err != nil || row == nil {
		return nil, err
	}
	return skillCompositionSpecFromRow(row), nil
}

func (r *SkillCompositionRepository) Upsert(ctx context.Context, spec SkillCompositionSpec) (bool, *SkillCompositionSpec, error) {
	if r.store == nil {
		return false, nil, fmt.Errorf("database store not available")
	}

	spec, err := normalizeSkillSpec(spec)
	if err != nil {
		return false, nil, err
	}

	existing, err := r.GetByName(ctx, spec.Name)
	if err != nil {
		return false, nil, err
	}
	if spec.ID == "" {
		if existing != nil && existing.ID != "" {
			spec.ID = existing.ID
		} else {
			spec.ID = NewID()
		}
	}

	rendered, path, err := r.render(ctx, spec)
	if err != nil {
		return false, nil, err
	}
	absBase, err := filepath.Abs(r.skillsDir)
	if err != nil {
		return false, nil, fmt.Errorf("resolve skills directory: %w", err)
	}
	absPath, err := filepath.Abs(path)
	if err != nil || !strings.HasPrefix(absPath, absBase+string(filepath.Separator)) {
		return false, nil, fmt.Errorf("skill path escapes skills directory")
	}
	if err := os.MkdirAll(absBase, 0o755); err != nil {
		return false, nil, fmt.Errorf("create skills directory: %w", err)
	}
	if err := os.WriteFile(absPath, rendered, 0o644); err != nil {
		return false, nil, fmt.Errorf("write skill file: %w", err)
	}

	spec.SourcePath = path
	spec.ContentHash = core.HashSHA256(rendered)

	triggersJSON, _ := json.Marshal(spec.Triggers)
	toolNames := make([]string, 0, len(spec.ToolChain))
	for _, step := range spec.ToolChain {
		if strings.TrimSpace(step.ToolName) != "" {
			toolNames = append(toolNames, strings.TrimSpace(step.ToolName))
		}
	}
	toolChainJSON, _ := json.Marshal(toolNames)

	if err := r.skills.Upsert(ctx, SkillRow{
		ID:                  spec.ID,
		Name:                spec.Name,
		Kind:                spec.Kind,
		Description:         spec.Description,
		SourcePath:          spec.SourcePath,
		ContentHash:         spec.ContentHash,
		TriggersJSON:        string(triggersJSON),
		ToolChainJSON:       string(toolChainJSON),
		PolicyOverridesJSON: strings.TrimSpace(string(spec.PolicyOverrides)),
		ScriptPath:          spec.ScriptPath,
		RiskLevel:           spec.RiskLevel,
		Enabled:             spec.Enabled,
		Version:             spec.Version,
		Author:              spec.Author,
		RegistrySource:      spec.RegistrySource,
	}); err != nil {
		return false, nil, err
	}

	return existing == nil, &spec, nil
}

func normalizeSkillSpec(spec SkillCompositionSpec) (SkillCompositionSpec, error) {
	spec.Name = strings.TrimSpace(spec.Name)
	spec.Kind = strings.ToLower(strings.TrimSpace(spec.Kind))
	spec.Description = strings.TrimSpace(spec.Description)
	spec.Content = strings.TrimSpace(spec.Content)
	spec.ScriptPath = strings.TrimSpace(spec.ScriptPath)
	spec.Version = strings.TrimSpace(spec.Version)
	spec.Author = strings.TrimSpace(spec.Author)
	spec.RegistrySource = strings.TrimSpace(spec.RegistrySource)
	spec.RiskLevel = strings.TrimSpace(spec.RiskLevel)

	if spec.Name == "" {
		return spec, fmt.Errorf("name is required")
	}
	if !skillNamePattern.MatchString(spec.Name) {
		return spec, fmt.Errorf("name must match %q", skillNamePattern.String())
	}
	if spec.Kind == "" {
		spec.Kind = "instruction"
	}
	if spec.Kind != "instruction" && spec.Kind != "structured" {
		return spec, fmt.Errorf("kind must be instruction or structured")
	}
	if spec.Priority <= 0 {
		spec.Priority = 5
	}
	if spec.Version == "" {
		spec.Version = "1.0.0"
	}
	if spec.Author == "" {
		spec.Author = "runtime"
	}
	if spec.RegistrySource == "" {
		spec.RegistrySource = "runtime"
	}
	if spec.RiskLevel == "" {
		spec.RiskLevel = "Caution"
	}
	switch spec.RiskLevel {
	case "Safe", "Caution", "Dangerous", "Forbidden":
	default:
		return spec, fmt.Errorf("risk_level must be one of Safe, Caution, Dangerous, Forbidden")
	}

	if spec.Kind == "instruction" && spec.Content == "" {
		return spec, fmt.Errorf("content is required for instruction skills")
	}
	if spec.Kind == "structured" && len(spec.ToolChain) == 0 {
		return spec, fmt.Errorf("tool_chain is required for structured skills")
	}
	for i := range spec.ToolChain {
		spec.ToolChain[i].ToolName = strings.TrimSpace(spec.ToolChain[i].ToolName)
		if spec.ToolChain[i].ToolName == "" {
			return spec, fmt.Errorf("tool_chain[%d].tool_name is required", i)
		}
	}
	return spec, nil
}

func (r *SkillCompositionRepository) render(ctx context.Context, spec SkillCompositionSpec) ([]byte, string, error) {
	switch spec.Kind {
	case "instruction":
		front, body, err := splitInstructionFrontmatter(spec.Content)
		if err != nil {
			return nil, "", err
		}
		meta, err := mergeInstructionFrontmatter(front, spec)
		if err != nil {
			return nil, "", err
		}
		doc := "---\n" + string(meta) + "---\n" + body + "\n"
		if err := r.verifyRenderedInstruction(ctx, doc, spec.Name); err != nil {
			return nil, "", err
		}
		return []byte(doc), filepath.Join(r.skillsDir, spec.Name+".md"), nil

	case "structured":
		type toolChainStep struct {
			Tool   string            `yaml:"tool"`
			Params map[string]string `yaml:"params,omitempty"`
		}
		type structuredManifest struct {
			Name        string          `yaml:"name"`
			Description string          `yaml:"description,omitempty"`
			Version     string          `yaml:"version,omitempty"`
			Author      string          `yaml:"author,omitempty"`
			Triggers    map[string]any  `yaml:"triggers,omitempty"`
			Priority    int             `yaml:"priority,omitempty"`
			ToolChain   []toolChainStep `yaml:"tool_chain,omitempty"`
		}

		manifest := structuredManifest{
			Name:        spec.Name,
			Description: spec.Description,
			Version:     spec.Version,
			Author:      spec.Author,
			Priority:    spec.Priority,
		}
		if len(spec.Triggers) > 0 {
			manifest.Triggers = map[string]any{"keywords": spec.Triggers}
		}
		for _, step := range spec.ToolChain {
			manifest.ToolChain = append(manifest.ToolChain, toolChainStep{
				Tool:   step.ToolName,
				Params: rawJSONToStringMap(step.Params),
			})
		}
		doc, err := yaml.Marshal(manifest)
		if err != nil {
			return nil, "", fmt.Errorf("marshal structured manifest: %w", err)
		}
		return doc, filepath.Join(r.skillsDir, spec.Name+".yaml"), nil
	default:
		return nil, "", fmt.Errorf("unsupported kind: %s", spec.Kind)
	}
}

// splitInstructionFrontmatter separates a skill document into its leading YAML frontmatter and its
// body. A document with no frontmatter returns a nil node and the whole document as the body.
//
// The split mirrors agent/skills.parseInstruction, the loader that reads the file back: open at a
// leading "---", close at the next "---". The two MUST agree, because the loader reads only the
// FIRST block and ignores everything after it.
func splitInstructionFrontmatter(content string) (*yaml.Node, string, error) {
	doc := strings.TrimSpace(content)
	if !strings.HasPrefix(doc, "---") {
		return nil, doc, nil
	}
	end := strings.Index(doc[3:], "---")
	if end < 0 {
		return nil, "", fmt.Errorf("unclosed frontmatter in skill content")
	}
	var node yaml.Node
	if err := yaml.Unmarshal([]byte(doc[3:end+3]), &node); err != nil {
		return nil, "", fmt.Errorf("invalid frontmatter in skill content: %w", err)
	}
	body := strings.TrimSpace(doc[end+6:])
	if len(node.Content) == 0 || node.Content[0].Kind != yaml.MappingNode {
		return nil, body, nil
	}
	return node.Content[0], body, nil
}

// mergeInstructionFrontmatter returns the single frontmatter block to write for an installed skill:
// the package's own block, PRESERVED WHOLE, with the registry fields it does not declare added to
// it.
//
// Preservation is deliberately GENERIC rather than a copy of the fields this package knows about
// (KOP-332). The installer used to build a block from the registry fields alone and prepend it to
// the untouched package content, so the written file carried TWO blocks. The loader reads the first
// one only, so every key the package declared and this package did not model was invisible at
// runtime -- including requires_feature, which gates a skill behind unset app settings. A gated
// skill therefore loaded and ran, failing OPEN. An enumerated fix would drop the next key the skill
// format gains in exactly the same way, silently.
//
// Only "name" is forced to the registry value. It is the skill's identity in the database and in
// the file path, and a package that disagreed would make the row and the loaded skill two different
// skills.
func mergeInstructionFrontmatter(front *yaml.Node, spec SkillCompositionSpec) ([]byte, error) {
	if front == nil {
		front = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	setMapValue(front, "name", spec.Name)
	for _, d := range []struct {
		key   string
		value any
	}{
		{"description", spec.Description},
		{"version", spec.Version},
		{"author", spec.Author},
		{"triggers", map[string][]string{"keywords": spec.Triggers}},
		{"priority", spec.Priority},
	} {
		if mapHasKey(front, d.key) || isZeroFrontmatterValue(d.value) {
			continue
		}
		setMapValue(front, d.key, d.value)
	}
	meta, err := yaml.Marshal(front)
	if err != nil {
		return nil, fmt.Errorf("marshal instruction frontmatter: %w", err)
	}
	return meta, nil
}

// verifyRenderedInstruction reads the document that is about to be written EXACTLY as the loader
// will read it, and refuses two outcomes.
//
// First, a self-granted privilege. cli_allowlist is live end to end: agent/skills.loader parses it,
// the daemon and the skill state sync copy it to the cli_allowlist column, and the scoped_cli tool
// runs any binary an enabled row names. No operator decision happens anywhere on that path. The
// installer used to drop the key by accident, because it discarded the package's whole frontmatter
// block. Keeping that block whole (KOP-332) would turn the accident into a silent grant, so the
// write fails closed instead. The operator, not the skill, decides: `roboticus skills grant-cli`
// records the grant, and this check reads it, so an ungranted declaration is still refused and
// the refusal is kept with the binaries it asked for.
//
// Second, an identity that does not match the row. The frontmatter is re-split with the same rule
// the loader uses, so any content that makes the loader see a different name, or see keys this
// check did not, is caught here rather than at runtime.
//
// The check runs on the rendered bytes, not on the caller's input, so it covers every caller of
// Upsert: the app installer, the compose-skill tool, and anything added later.
func (r *SkillCompositionRepository) verifyRenderedInstruction(ctx context.Context, doc, name string) error {
	front, _, err := splitInstructionFrontmatter(doc)
	if err != nil {
		return fmt.Errorf("rendered skill frontmatter does not parse: %w", err)
	}
	var seen struct {
		Name         string   `yaml:"name"`
		CLIAllowlist []string `yaml:"cli_allowlist"`
	}
	if front != nil {
		if err := front.Decode(&seen); err != nil {
			return fmt.Errorf("rendered skill frontmatter does not parse: %w", err)
		}
	}
	if len(seen.CLIAllowlist) > 0 {
		// A skill never grants itself a binary. The operator does, with `roboticus skills grant`, and the
		// grant is read here rather than at the call site so every caller of Upsert is covered by the
		// one check. An ungranted declaration fails closed, and the refusal goes in the trail with the
		// binaries it asked for, so the operator deciding on the grant can see what wanted it.
		missing, err := r.grants().UngrantedBinaries(ctx, name, seen.CLIAllowlist)
		if err != nil {
			return fmt.Errorf("read cli_allowlist grants for skill %q: %w", name, err)
		}
		if len(missing) > 0 {
			reason := fmt.Sprintf("declared cli_allowlist %v, not granted: %v", seen.CLIAllowlist, missing)
			if recErr := r.grants().RecordRefusal(ctx, name, seen.CLIAllowlist, reason); recErr != nil {
				return fmt.Errorf("record cli_allowlist refusal for skill %q: %w", name, recErr)
			}
			return fmt.Errorf(
				"skill %q declares cli_allowlist %v: a skill cannot grant itself command-line binaries. "+
					"No operator grant covers %v. Run `roboticus skills grant-cli %s %s` to allow them",
				name, seen.CLIAllowlist, missing, name, strings.Join(missing, " "))
		}
	}
	if seen.Name != name {
		return fmt.Errorf("rendered skill frontmatter names %q, but the skill row is %q", seen.Name, name)
	}
	return nil
}

func isZeroFrontmatterValue(value any) bool {
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v) == ""
	case int:
		return v == 0
	case map[string][]string:
		return len(v["keywords"]) == 0
	default:
		return false
	}
}

func mapHasKey(node *yaml.Node, key string) bool {
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return true
		}
	}
	return false
}

// setMapValue replaces key's value in a mapping node, or appends the pair when the key is absent.
func setMapValue(node *yaml.Node, key string, value any) {
	var valueNode yaml.Node
	raw, err := yaml.Marshal(value)
	if err != nil || yaml.Unmarshal(raw, &valueNode) != nil || len(valueNode.Content) == 0 {
		return
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			node.Content[i+1] = valueNode.Content[0]
			return
		}
	}
	node.Content = append(node.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		valueNode.Content[0])
}

func skillCompositionSpecFromRow(row *SkillRow) *SkillCompositionSpec {
	spec := &SkillCompositionSpec{
		ID:             row.ID,
		Name:           row.Name,
		Kind:           row.Kind,
		Description:    row.Description,
		Enabled:        row.Enabled,
		Version:        row.Version,
		Author:         row.Author,
		RegistrySource: row.RegistrySource,
		ScriptPath:     row.ScriptPath,
		RiskLevel:      row.RiskLevel,
		SourcePath:     row.SourcePath,
		ContentHash:    row.ContentHash,
	}
	_ = json.Unmarshal([]byte(row.TriggersJSON), &spec.Triggers)
	var toolNames []string
	_ = json.Unmarshal([]byte(row.ToolChainJSON), &toolNames)
	for _, name := range toolNames {
		spec.ToolChain = append(spec.ToolChain, SkillCompositionStep{ToolName: name})
	}
	if strings.TrimSpace(row.PolicyOverridesJSON) != "" {
		spec.PolicyOverrides = json.RawMessage(row.PolicyOverridesJSON)
	}
	return spec
}

func rawJSONToStringMap(raw json.RawMessage) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil
	}
	if len(payload) == 0 {
		return nil
	}
	out := make(map[string]string, len(payload))
	for key, value := range payload {
		out[key] = fmt.Sprint(value)
	}
	return out
}
