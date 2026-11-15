package db

import (
	"context"
	"fmt"

	"gopkg.in/yaml.v3"
)

// instructionFields are the frontmatter fields of a packaged skill that also belong in its database
// row. The file keeps every field it declares; this is only the subset the row models.
type instructionFields struct {
	Description string             `yaml:"description"`
	Triggers    instructionKeyword `yaml:"triggers"`
	Priority    int                `yaml:"priority"`

	// CLIAllowlist is NOT written to the row. It is read only to refuse the install. See
	// errDeclaredCLIAllowlist.
	CLIAllowlist []string `yaml:"cli_allowlist"`
}

// instructionKeyword accepts both trigger spellings the skill format allows: a bare keyword list,
// and a mapping with a keywords list. agent/skills.Trigger accepts the same two, and a reader that
// took only one of them would silently drop the triggers of every package using the other.
type instructionKeyword struct {
	Keywords []string
}

func (t *instructionKeyword) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.SequenceNode {
		return node.Decode(&t.Keywords)
	}
	var shape struct {
		Keywords []string `yaml:"keywords"`
	}
	if err := node.Decode(&shape); err != nil {
		return err
	}
	t.Keywords = shape.Keywords
	return nil
}

// instructionMetadata reads the subset of a packaged skill's frontmatter that the database row
// carries. A skill with no frontmatter yields empty fields rather than an error: the file format
// does not require a block, and the row's defaults still apply.
func instructionMetadata(content string) (instructionFields, error) {
	front, _, err := splitInstructionFrontmatter(content)
	if err != nil || front == nil {
		return instructionFields{}, err
	}
	var fields instructionFields
	if err := front.Decode(&fields); err != nil {
		return instructionFields{}, fmt.Errorf("invalid frontmatter in skill content: %w", err)
	}
	return fields, nil
}

// Installer handles skill installation, activation, and filesystem management.
// This logic was extracted from routes/session_detail.go to comply with
// architecture_rules.md §4.1 (connectors do parse→call→format only).
type Installer struct {
	store     *Store
	skillsDir string
}

// NewInstaller creates a skill installer for the given directory and store.
func NewInstaller(store *Store, skillsDir string) *Installer {
	return &Installer{store: store, skillsDir: skillsDir}
}

// Install writes a skill file to disk and registers it in the database.
func (si *Installer) Install(ctx context.Context, name, content string) (string, error) {
	if name == "" || content == "" {
		return "", fmt.Errorf("name and content are required")
	}
	// The package's own frontmatter also describes the skill, so the database row is read from it
	// rather than left empty (KOP-332). Without this the installed skill has no description and no
	// triggers, whatever the package declared.
	meta, err := instructionMetadata(content)
	if err != nil {
		return "", err
	}
	if len(meta.CLIAllowlist) > 0 {
		return "", fmt.Errorf(
			"skill %q declares cli_allowlist %v: a skill cannot grant itself command-line binaries. "+
				"An operator grant surface is KOP-346. Until it exists, place the file in the skills "+
				"directory yourself if you intend the grant", name, meta.CLIAllowlist)
	}
	repo := NewSkillCompositionRepository(QuerierOrNil(si.store), si.skillsDir)
	_, spec, err := repo.Upsert(ctx, SkillCompositionSpec{
		Name:           name,
		Kind:           "instruction",
		Content:        content,
		Description:    meta.Description,
		Triggers:       meta.Triggers.Keywords,
		Priority:       meta.Priority,
		Enabled:        true,
		Version:        "1.0.0",
		Author:         "catalog",
		RegistrySource: "catalog",
		RiskLevel:      "Caution",
	})
	if err != nil {
		return "", err
	}
	return spec.SourcePath, nil
}
