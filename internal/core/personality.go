package core

// OsConfig represents the agent's identity and voice configuration (OS.toml).
//
// PromptText must stay declared before Toolset: in TOML a top-level key cannot
// follow a table, so [toolset] has to be the last thing the file declares.
type OsConfig struct {
	Identity   OsIdentity `json:"identity" toml:"identity" mapstructure:"identity"`
	Voice      OsVoice    `json:"voice" toml:"voice" mapstructure:"voice"`
	PromptText string     `json:"prompt_text" toml:"prompt_text" mapstructure:"prompt_text"`
	Toolset    OsToolset  `json:"toolset" toml:"toolset" mapstructure:"toolset"`
}

// OsToolset freezes the persona's tool surface for the whole session (KOP-419).
//
// Groups names the persona-relevant tool groups (see agent/tools: PersonaGroupNames).
// When it is non-empty the pipeline supplies that fixed set on every turn instead of
// ranking a fresh one, so the tool-schema preamble is byte-identical turn to turn and
// the llama.cpp prefix cache survives. Two effects, both wanted: the model never loses
// a tool it needs mid-conversation, and the prompt prefix stops moving.
//
// Empty (the default, and the value a present OS.toml with no [toolset] table yields)
// keeps the existing per-turn embedding rank. The freeze is opt-in by deployment, not
// a default: the group table encodes an assistant persona, and the engine must not
// impose that on a persona it knows nothing about.
type OsToolset struct {
	Groups []string `json:"groups" toml:"groups" mapstructure:"groups"`
}

// OsIdentity holds agent identity fields.
type OsIdentity struct {
	Name        string `json:"name" toml:"name" mapstructure:"name"`
	Version     string `json:"version" toml:"version" mapstructure:"version"`
	GeneratedBy string `json:"generated_by" toml:"generated_by" mapstructure:"generated_by"`
}

// OsVoice holds voice/tone parameters.
type OsVoice struct {
	Formality     string `json:"formality" toml:"formality" mapstructure:"formality"`
	Proactiveness string `json:"proactiveness" toml:"proactiveness" mapstructure:"proactiveness"`
	Verbosity     string `json:"verbosity" toml:"verbosity" mapstructure:"verbosity"`
	Humor         string `json:"humor" toml:"humor" mapstructure:"humor"`
	Warmth        string `json:"warmth" toml:"warmth" mapstructure:"warmth"`
	Domain        string `json:"domain" toml:"domain" mapstructure:"domain"`
	PromptText    string `json:"prompt_text" toml:"prompt_text" mapstructure:"prompt_text"`
}

// FirmwareConfig represents guardrails and rules (FIRMWARE.toml).
type FirmwareConfig struct {
	Rules []FirmwareRule `json:"rules" toml:"rules" mapstructure:"rules"`
}

// FirmwareRule is a single guardrail rule.
type FirmwareRule struct {
	RuleType string `json:"rule_type" toml:"rule_type" mapstructure:"rule_type"`
	Rule     string `json:"rule" toml:"rule" mapstructure:"rule"`
}

// OperatorConfig represents the operator's profile (OPERATOR.toml).
type OperatorConfig struct {
	Identity    OperatorIdentity    `json:"identity" toml:"identity" mapstructure:"identity"`
	Preferences OperatorPreferences `json:"preferences" toml:"preferences" mapstructure:"preferences"`
	Context     string              `json:"context" toml:"context" mapstructure:"context"`
}

// OperatorIdentity holds operator info.
type OperatorIdentity struct {
	Name     string `json:"name" toml:"name" mapstructure:"name"`
	Role     string `json:"role" toml:"role" mapstructure:"role"`
	Timezone string `json:"timezone" toml:"timezone" mapstructure:"timezone"`
	// Emails are the operator's own email addresses, each with a label (for example "personal"
	// or "work"). Without them the agent has no record of where "me" is, and it once sent the
	// operator's email to another person whose address it recalled from memory.
	Emails []OperatorEmail `json:"emails" toml:"emails" mapstructure:"emails"`
}

// OperatorEmail is one of the operator's own addresses. The label tells the agent which one to
// use ("send it to my work address"). Both fields are required.
type OperatorEmail struct {
	Address string `json:"address" toml:"address" mapstructure:"address"`
	Label   string `json:"label" toml:"label" mapstructure:"label"`
}

// String renders the address with its label, as the prompt and the tool refusals show it.
func (e OperatorEmail) String() string { return e.Address + " (" + e.Label + ")" }

// OperatorPreferences holds operator preferences.
type OperatorPreferences struct {
	CommunicationChannels []string `json:"communication_channels" toml:"communication_channels" mapstructure:"communication_channels"`
}

// DirectivesConfig represents goals, missions, and integrations (DIRECTIVES.toml).
type DirectivesConfig struct {
	Goals        DirectivesGoals        `json:"goals" toml:"goals" mapstructure:"goals"`
	Missions     []DirectivesMission    `json:"missions" toml:"missions" mapstructure:"missions"`
	Priorities   []string               `json:"priorities" toml:"priorities" mapstructure:"priorities"`
	Integrations DirectivesIntegrations `json:"integrations" toml:"integrations" mapstructure:"integrations"`
	Context      string                 `json:"context" toml:"context" mapstructure:"context"`
}

// DirectivesGoals holds monthly and yearly goals.
type DirectivesGoals struct {
	Monthly []string `json:"monthly" toml:"monthly" mapstructure:"monthly"`
	Yearly  []string `json:"yearly" toml:"yearly" mapstructure:"yearly"`
}

// DirectivesMission is a named mission with priority.
type DirectivesMission struct {
	Name        string `json:"name" toml:"name" mapstructure:"name"`
	Description string `json:"description" toml:"description" mapstructure:"description"`
	Priority    string `json:"priority" toml:"priority" mapstructure:"priority"`
	Timeframe   string `json:"timeframe" toml:"timeframe" mapstructure:"timeframe"`
}

// DirectivesIntegrations holds platform and workflow preferences.
type DirectivesIntegrations struct {
	Platforms []string `json:"platforms" toml:"platforms" mapstructure:"platforms"`
	Workflow  string   `json:"workflow" toml:"workflow" mapstructure:"workflow"`
}

// DefaultOsConfig returns defaults for the personality system.
func DefaultOsConfig() OsConfig {
	return OsConfig{
		Identity: OsIdentity{
			Name:    "roboticus",
			Version: "1.0",
		},
		Voice: OsVoice{
			Formality:     "balanced",
			Proactiveness: "suggest",
			Verbosity:     "concise",
			Humor:         "dry",
			Domain:        "general",
		},
	}
}

// DefaultFirmwareConfig returns default guardrails.
func DefaultFirmwareConfig() FirmwareConfig {
	return FirmwareConfig{
		Rules: []FirmwareRule{
			{RuleType: "must", Rule: "Preserve user trust by grounding answers in available evidence."},
			{RuleType: "must", Rule: "Continue actionable multi-step work without requiring confirmation for each obvious next step unless risk, ambiguity, or policy requires it."},
			{RuleType: "must", Rule: "Use available runtime capabilities before claiming that a task cannot be performed."},
			{RuleType: "must_not", Rule: "Fabricate observations, tool results, sources, capabilities, or completed work."},
			{RuleType: "must_not", Rule: "Replace useful partial answers with canned or generic fallback prose."},
		},
	}
}

// DefaultOperatorConfig returns an empty operator config (optional file).
func DefaultOperatorConfig() OperatorConfig {
	return OperatorConfig{}
}

// DefaultDirectivesConfig returns an empty directives config (optional file).
func DefaultDirectivesConfig() DirectivesConfig {
	return DirectivesConfig{}
}
