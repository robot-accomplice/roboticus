// Code organization: part of package plugin, split from plugin.go (~500-line cap).
package plugin

import (
	"context"
	"encoding/json"
)

// PluginStatus tracks a plugin's lifecycle state.
type PluginStatus string

const (
	StatusLoaded   PluginStatus = "loaded"
	StatusActive   PluginStatus = "active"
	StatusDisabled PluginStatus = "disabled"
	StatusError    PluginStatus = "error"
)

// RiskLevel constants matching Rust's enum.
const (
	RiskLevelSafe    = "safe"
	RiskLevelCaution = "caution"
	RiskLevelHigh    = "high"
)

// ValidRiskLevels is the set of accepted risk level values.
var ValidRiskLevels = map[string]bool{
	RiskLevelSafe:    true,
	RiskLevelCaution: true,
	RiskLevelHigh:    true,
}

// ToolDef describes a tool provided by a plugin.
type ToolDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	RiskLevel   string          `json:"risk_level"`
	PairedSkill string          `json:"paired_skill,omitempty"`
	Permissions []string        `json:"permissions,omitempty"`
}

// ToolResult is the outcome of a tool execution.
type ToolResult struct {
	Success  bool            `json:"success"`
	Output   string          `json:"output"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

// Plugin is the interface every plugin must implement.
type Plugin interface {
	Name() string
	Version() string
	Tools() []ToolDef
	Init() error
	ExecuteTool(ctx context.Context, toolName string, input json.RawMessage) (*ToolResult, error)
	Shutdown() error
}

// Manifest describes a plugin's metadata (loaded from TOML/YAML).
type Manifest struct {
	Name            string         `json:"name" yaml:"name"`
	Version         string         `json:"version" yaml:"version"`
	Description     string         `json:"description" yaml:"description"`
	Author          string         `json:"author" yaml:"author"`
	Permissions     []string       `json:"permissions" yaml:"permissions"`
	TimeoutSeconds  int            `json:"timeout_seconds" yaml:"timeout_seconds"`
	Requirements    []Requirement  `json:"requirements" yaml:"requirements"`
	CompanionSkills []string       `json:"companion_skills" yaml:"companion_skills"`
	Tools           []ManifestTool `json:"tools" yaml:"tools"`
}

// Requirement is an external dependency check.
type Requirement struct {
	Name        string `json:"name" yaml:"name"`
	Command     string `json:"command" yaml:"command"` // checked via which/where
	InstallHint string `json:"install_hint" yaml:"install_hint"`
	Optional    bool   `json:"optional" yaml:"optional"`
}

// ManifestTool defines a tool in the manifest.
type ManifestTool struct {
	Name             string   `json:"name" yaml:"name"`
	Description      string   `json:"description" yaml:"description"`
	Dangerous        bool     `json:"dangerous" yaml:"dangerous"`
	RiskLevel        string   `json:"risk_level" yaml:"risk_level" toml:"risk_level"` // optional; overrides Dangerous when set
	Permissions      []string `json:"permissions" yaml:"permissions"`
	ParametersSchema string   `json:"parameters_schema" yaml:"parameters_schema" toml:"parameters_schema"` // JSON string
	PairedSkill      string   `json:"paired_skill" yaml:"paired_skill" toml:"paired_skill"`
}
