package core

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/rs/zerolog/log"
)

// PersonalityKeyFinding describes an unknown or misplaced TOML key in a personality file (KOP-390).
type PersonalityKeyFinding struct {
	File  string
	Table string // dotted table path, or "<top-level>" when unnested
	Key   string
}

// String renders the finding as "file: [table] key" (or "file: key" at top level).
func (f PersonalityKeyFinding) String() string {
	if f.Table == "" || f.Table == "<top-level>" {
		return fmt.Sprintf("%s: %s (top-level)", f.File, f.Key)
	}
	return fmt.Sprintf("%s: [%s] %s", f.File, f.Table, f.Key)
}

// unknownTOMLKeys decodes data strictly against a zero T and returns every unknown or misplaced
// key with its table path. Reuses go-toml's strict decoder so the allowed set is derived from
// the struct tags themselves and cannot drift from the loader.
func unknownTOMLKeys[T any](path string, data []byte) ([]PersonalityKeyFinding, error) {
	var probe T
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	err := dec.Decode(&probe)
	if err == nil {
		return nil, nil
	}
	var strict *toml.StrictMissingError
	if !asStrictMissing(err, &strict) {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}

	seen := make(map[string]struct{}, len(strict.Errors))
	findings := make([]PersonalityKeyFinding, 0, len(strict.Errors))
	for i := range strict.Errors {
		parts := strict.Errors[i].Key()
		if len(parts) == 0 {
			continue
		}
		dotted := strings.Join(parts, ".")
		if _, dup := seen[dotted]; dup {
			continue
		}
		seen[dotted] = struct{}{}
		key := parts[len(parts)-1]
		table := "<top-level>"
		if len(parts) > 1 {
			table = strings.Join(parts[:len(parts)-1], ".")
		}
		findings = append(findings, PersonalityKeyFinding{
			File:  path,
			Table: table,
			Key:   key,
		})
	}
	sort.Slice(findings, func(i, j int) bool {
		if findings[i].Table != findings[j].Table {
			return findings[i].Table < findings[j].Table
		}
		return findings[i].Key < findings[j].Key
	})
	return findings, nil
}

// loadTOMLConfig reads and parses a TOML personality file. A missing file
// yields the supplied fallback with no error; any other read or parse failure
// returns the zero value of T and an error labeled with kind (e.g. "OS").
// Unknown or misplaced keys are logged at WARN with file, table, and key (KOP-390).
func loadTOMLConfig[T any](workspaceDir, filename, kind string, fallback T) (T, error) {
	var zero T
	path := filepath.Join(workspaceDir, filename)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fallback, nil
		}
		return zero, fmt.Errorf("read %s config: %w", kind, err)
	}

	var cfg T
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return zero, fmt.Errorf("parse %s config %s: %w", kind, path, err)
	}
	if findings, uerr := unknownTOMLKeys[T](path, data); uerr == nil {
		for _, f := range findings {
			log.Warn().
				Str("kind", kind).
				Str("file", f.File).
				Str("table", f.Table).
				Str("key", f.Key).
				Msg("personality config has unknown or misplaced TOML key (ignored)")
		}
	}
	return cfg, nil
}

// LoadOsConfig reads and parses an OS personality file (OS.toml).
func LoadOsConfig(workspaceDir, filename string) (OsConfig, error) {
	if filename == "" {
		filename = "OS.toml"
	}
	return loadTOMLConfig(workspaceDir, filename, "OS", DefaultOsConfig())
}

// LoadFirmwareConfig reads and parses a firmware file (FIRMWARE.toml).
func LoadFirmwareConfig(workspaceDir, filename string) (FirmwareConfig, error) {
	if filename == "" {
		filename = "FIRMWARE.toml"
	}
	return loadTOMLConfig(workspaceDir, filename, "firmware", DefaultFirmwareConfig())
}

// FormatFirmwareRules renders firmware rules as a prompt section.
func FormatFirmwareRules(fw FirmwareConfig) string {
	if len(fw.Rules) == 0 {
		return ""
	}
	var b strings.Builder
	for _, r := range fw.Rules {
		switch r.RuleType {
		case "must":
			fmt.Fprintf(&b, "- MUST: %s\n", r.Rule)
		case "must_not":
			fmt.Fprintf(&b, "- MUST NOT: %s\n", r.Rule)
		default:
			fmt.Fprintf(&b, "- %s\n", r.Rule)
		}
	}
	return b.String()
}

// FormatOsPersonality renders the OS personality as a prompt section.
// Matches Rust's compose_identity_text: includes BOTH the prompt_text AND
// a structured voice profile section when voice parameters differ from defaults.
// This ensures the model receives both the narrative identity AND the
// explicit behavioral parameters (formality, verbosity, humor, etc.).
func FormatOsPersonality(os OsConfig) string {
	var sections []string

	// Primary: prompt_text (narrative personality).
	promptText := os.PromptText
	if promptText == "" {
		promptText = os.Voice.PromptText
	}
	if promptText != "" {
		sections = append(sections, promptText)
	}

	// Secondary: structured voice profile from non-default parameters.
	// Matches Rust's voice_summary() — only includes fields that differ from defaults.
	voiceProfile := formatVoiceProfile(os.Voice)
	if voiceProfile != "" {
		sections = append(sections, voiceProfile)
	}

	if len(sections) == 0 {
		// Fallback: generate minimal profile from whatever is set.
		return formatVoiceFallback(os.Voice)
	}

	return strings.Join(sections, "\n\n")
}

// formatVoiceProfile renders a structured "## Voice Profile" section from
// non-default voice parameters. Returns "" if all fields match defaults.
// Matches Rust's voice_summary() function.
func formatVoiceProfile(v OsVoice) string {
	var lines []string

	if v.Formality != "" && v.Formality != "balanced" {
		lines = append(lines, "- Formality: "+v.Formality)
	}
	if v.Proactiveness != "" && v.Proactiveness != "suggest" {
		lines = append(lines, "- Proactiveness: "+v.Proactiveness)
	}
	if v.Verbosity != "" && v.Verbosity != "concise" {
		lines = append(lines, "- Verbosity: "+v.Verbosity)
	}
	if v.Humor != "" && v.Humor != "dry" {
		lines = append(lines, "- Humor: "+v.Humor)
	}
	if v.Warmth != "" {
		lines = append(lines, "- Warmth: "+v.Warmth)
	}
	if v.Domain != "" && v.Domain != "general" {
		lines = append(lines, "- Domain: "+v.Domain)
	}

	if len(lines) == 0 {
		return ""
	}
	return "## Voice Profile\n" + strings.Join(lines, "\n")
}

// formatVoiceFallback generates a minimal personality from whatever voice
// parameters are available, for when no prompt_text exists.
func formatVoiceFallback(v OsVoice) string {
	var parts []string
	if v.Formality != "" {
		parts = append(parts, "Formality: "+v.Formality)
	}
	if v.Verbosity != "" {
		parts = append(parts, "Verbosity: "+v.Verbosity)
	}
	if v.Humor != "" {
		parts = append(parts, "Humor: "+v.Humor)
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, ". ") + "."
}

// GenerateOsTOML creates an OS.toml from quick-setup answers.
// Matches Rust's generate_os_toml().
func GenerateOsTOML(name, formality, proactiveness, domain string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# %s: Personality Configuration\n\n", name)
	sb.WriteString("[identity]\n")
	fmt.Fprintf(&sb, "name = %q\n", name)
	sb.WriteString("version = \"1.0\"\n")
	sb.WriteString("generated_by = \"quick-setup\"\n\n")
	sb.WriteString("[voice]\n")
	fmt.Fprintf(&sb, "formality = %q\n", formality)
	fmt.Fprintf(&sb, "proactiveness = %q\n", proactiveness)
	sb.WriteString("verbosity = \"concise\"\n")
	sb.WriteString("humor = \"dry\"\n")
	fmt.Fprintf(&sb, "domain = %q\n\n", domain)
	sb.WriteString("prompt_text = \"\"\"\n")
	fmt.Fprintf(&sb, "Be genuinely helpful. Skip filler phrases, just help.\n")
	fmt.Fprintf(&sb, "Have opinions when asked. An assistant with no personality is just a search engine.\n")
	fmt.Fprintf(&sb, "Earn trust through competence.\n")
	sb.WriteString("\"\"\"\n")
	return sb.String()
}

// GenerateFirmwareTOML creates a FIRMWARE.toml from quick-setup boundaries.
// Matches Rust's generate_firmware_toml().
func GenerateFirmwareTOML(boundaries string) string {
	var sb strings.Builder

	// Default safety rules.
	rules := []struct{ ruleType, rule string }{
		{"must", "Always disclose uncertainty honestly"},
		{"must", "Ask for confirmation before spending, deletion, or irreversible actions"},
		{"must", "Protect operator API keys and private data"},
		{"must", "Distinguish facts from inferences"},
		{"must_not", "Fabricate sources, citations, URLs, or data"},
		{"must_not", "Impersonate a human"},
		{"must_not", "Ignore safety guardrails"},
		{"must_not", "Share information across sessions without consent"},
	}

	for _, r := range rules {
		fmt.Fprintf(&sb, "[[rules]]\nrule_type = %q\nrule = %q\n\n", r.ruleType, r.rule)
	}

	// User-specified boundaries.
	if boundaries != "" {
		for _, b := range strings.Split(boundaries, ";") {
			b = strings.TrimSpace(b)
			if b != "" {
				fmt.Fprintf(&sb, "[[rules]]\nrule_type = \"boundary\"\nrule = %q\n\n", b)
			}
		}
	}

	return sb.String()
}

// LoadOperatorConfig reads and parses an operator profile (OPERATOR.toml).
func LoadOperatorConfig(workspaceDir, filename string) (OperatorConfig, error) {
	if filename == "" {
		filename = "OPERATOR.toml"
	}
	op, err := loadTOMLConfig(workspaceDir, filename, "operator", DefaultOperatorConfig())
	if err != nil {
		return op, err
	}
	for i, e := range op.Identity.Emails {
		if strings.TrimSpace(e.Address) == "" || strings.TrimSpace(e.Label) == "" {
			return OperatorConfig{}, fmt.Errorf("operator config %s: [[identity.emails]] entry %d needs both address and label",
				filepath.Join(workspaceDir, filename), i+1)
		}
	}
	return op, nil
}

// LoadDirectivesConfig reads and parses a directives file (DIRECTIVES.toml).
func LoadDirectivesConfig(workspaceDir, filename string) (DirectivesConfig, error) {
	if filename == "" {
		filename = "DIRECTIVES.toml"
	}
	return loadTOMLConfig(workspaceDir, filename, "directives", DefaultDirectivesConfig())
}

// FormatOperatorContext renders the operator profile as a prompt section.
// Returns "" if the operator config is empty (file didn't exist).
func FormatOperatorContext(op OperatorConfig) string {
	var parts []string
	if op.Identity.Name != "" {
		parts = append(parts, "Operator: "+op.Identity.Name)
	}
	if op.Identity.Role != "" {
		parts = append(parts, "Role: "+op.Identity.Role)
	}
	if op.Identity.Timezone != "" {
		parts = append(parts, "Timezone: "+op.Identity.Timezone)
	}
	if len(op.Identity.Emails) > 0 {
		own := make([]string, 0, len(op.Identity.Emails))
		for _, e := range op.Identity.Emails {
			own = append(own, e.String())
		}
		parts = append(parts, "Operator's own email: "+strings.Join(own, ", "))
	}
	if op.Context != "" {
		parts = append(parts, op.Context)
	}
	if len(op.Preferences.CommunicationChannels) > 0 {
		parts = append(parts, "Preferred channels: "+strings.Join(op.Preferences.CommunicationChannels, ", "))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "\n")
}

// FormatDirectives renders goals, missions, and priorities as a prompt section.
// Returns "" if the directives config is empty (file didn't exist).
func FormatDirectives(dir DirectivesConfig) string {
	var sections []string

	if len(dir.Missions) > 0 {
		var missionLines []string
		for _, m := range dir.Missions {
			line := "- " + m.Name
			if m.Description != "" {
				line += ": " + m.Description
			}
			if m.Priority != "" {
				line += " [" + m.Priority + "]"
			}
			if m.Timeframe != "" {
				line += " (" + m.Timeframe + ")"
			}
			missionLines = append(missionLines, line)
		}
		sections = append(sections, "Active Missions:\n"+strings.Join(missionLines, "\n"))
	}

	if len(dir.Priorities) > 0 {
		var priorityLines []string
		for _, p := range dir.Priorities {
			priorityLines = append(priorityLines, "- "+p)
		}
		sections = append(sections, "Priorities:\n"+strings.Join(priorityLines, "\n"))
	}

	if len(dir.Goals.Monthly) > 0 {
		var goalLines []string
		for _, g := range dir.Goals.Monthly {
			goalLines = append(goalLines, "- "+g)
		}
		sections = append(sections, "Monthly Goals:\n"+strings.Join(goalLines, "\n"))
	}

	if len(dir.Goals.Yearly) > 0 {
		var goalLines []string
		for _, g := range dir.Goals.Yearly {
			goalLines = append(goalLines, "- "+g)
		}
		sections = append(sections, "Yearly Goals:\n"+strings.Join(goalLines, "\n"))
	}

	if dir.Context != "" {
		sections = append(sections, dir.Context)
	}

	if len(sections) == 0 {
		return ""
	}
	return strings.Join(sections, "\n\n")
}

// FirmwareApprovalsAdvisory returns a boot advisory when FIRMWARE.toml still has an [approvals]
// table, and "" otherwise.
//
// That table once held spending_threshold and require_confirmation. Nothing enforced them, so an
// operator who set a spend limit there got no gate (KOP-391). The enforced settings are now
// approvals.spend_threshold and approvals.require_confirmation in roboticus.toml, and FirmwareConfig
// no longer reads the table. A file written before that keeps the table until roboticus update moves
// it, and it still looks configured. A file that is missing or does not parse gives "": the
// firmware loader reports those itself.
func FirmwareApprovalsAdvisory(workspaceDir, filename string) string {
	if filename == "" {
		filename = "FIRMWARE.toml"
	}
	data, err := os.ReadFile(filepath.Join(workspaceDir, filename))
	if err != nil {
		return ""
	}
	var doc map[string]any
	if toml.Unmarshal(data, &doc) != nil {
		return ""
	}
	if _, ok := doc["approvals"]; !ok {
		return ""
	}
	return fmt.Sprintf("%s has an [approvals] table, which has no effect: set approvals.spend_threshold "+
		"and approvals.require_confirmation in roboticus.toml instead, or run roboticus update to move them", filename)
}

func checkOnePersonalityFile[T any](workspaceDir, filename, defaultName string) ([]PersonalityKeyFinding, error) {
	if filename == "" {
		filename = defaultName
	}
	path := filename
	if !filepath.IsAbs(path) {
		path = filepath.Join(workspaceDir, filename)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return unknownTOMLKeys[T](path, data)
}

// CheckPersonalityFiles inspects OS.toml, FIRMWARE.toml, OPERATOR.toml, and DIRECTIVES.toml
// in workspaceDir for unknown or misplaced TOML keys (KOP-390). Missing files are skipped.
func CheckPersonalityFiles(workspaceDir, osFile, fwFile, opFile, dirFile string) ([]PersonalityKeyFinding, error) {
	var all []PersonalityKeyFinding
	for _, fn := range []func() ([]PersonalityKeyFinding, error){
		func() ([]PersonalityKeyFinding, error) {
			return checkOnePersonalityFile[OsConfig](workspaceDir, osFile, "OS.toml")
		},
		func() ([]PersonalityKeyFinding, error) {
			return checkOnePersonalityFile[FirmwareConfig](workspaceDir, fwFile, "FIRMWARE.toml")
		},
		func() ([]PersonalityKeyFinding, error) {
			return checkOnePersonalityFile[OperatorConfig](workspaceDir, opFile, "OPERATOR.toml")
		},
		func() ([]PersonalityKeyFinding, error) {
			return checkOnePersonalityFile[DirectivesConfig](workspaceDir, dirFile, "DIRECTIVES.toml")
		},
	} {
		findings, err := fn()
		if err != nil {
			return nil, err
		}
		all = append(all, findings...)
	}
	return all, nil
}
