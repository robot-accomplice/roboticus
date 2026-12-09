package core

import "fmt"

// TurnEnvelope is the size of one kind of turn envelope: the context budget in tokens and the
// tool cap (0 = no cap). In config, 0 for a key means its default.
type TurnEnvelope struct {
	ContextBudget int `json:"context_budget" toml:"context_budget" mapstructure:"context_budget"`
	MaxTools      int `json:"max_tools" toml:"max_tools" mapstructure:"max_tools"`
}

// TurnEnvelopesConfig sizes each kind of turn envelope ([turn_envelopes.<kind>]). The turn policy
// decides which kind a turn gets; these keys decide how large it is.
type TurnEnvelopesConfig struct {
	// Heavy: complex, code and multi-step task turns.
	Heavy TurnEnvelope `json:"heavy" toml:"heavy" mapstructure:"heavy"`
	// Standard: a normal turn later in a session.
	Standard TurnEnvelope `json:"standard" toml:"standard" mapstructure:"standard"`
	// StandardEarly: a normal turn in the first EarlySessionTurns turns of a session.
	StandardEarly TurnEnvelope `json:"standard_early" toml:"standard_early" mapstructure:"standard_early"`
	// EarlySessionTurns is how many turns count as early. 0 = auto (DefaultEarlySessionTurns).
	EarlySessionTurns int `json:"early_session_turns" toml:"early_session_turns" mapstructure:"early_session_turns"`
	// Widened: a light envelope widened after its first pass proved too small.
	Widened TurnEnvelope `json:"widened" toml:"widened" mapstructure:"widened"`
	// Conversational: a simple conversational turn.
	Conversational TurnEnvelope `json:"conversational" toml:"conversational" mapstructure:"conversational"`
	// ContextSetting: a turn that only gives context.
	ContextSetting TurnEnvelope `json:"context_setting" toml:"context_setting" mapstructure:"context_setting"`
	// Inspection: a turn that reads files.
	Inspection TurnEnvelope `json:"inspection" toml:"inspection" mapstructure:"inspection"`
	// Delegation: a turn that hands work to a subagent.
	Delegation TurnEnvelope `json:"delegation" toml:"delegation" mapstructure:"delegation"`
	// AnalysisAuthoring: a turn that writes an analysis from sources.
	AnalysisAuthoring TurnEnvelope `json:"analysis_authoring" toml:"analysis_authoring" mapstructure:"analysis_authoring"`
	// WebRead: a turn that reads the web.
	WebRead TurnEnvelope `json:"web_read" toml:"web_read" mapstructure:"web_read"`
	// MemoryAction: a turn that acts on memory.
	MemoryAction TurnEnvelope `json:"memory_action" toml:"memory_action" mapstructure:"memory_action"`
	// SourceCode: a task on source code.
	SourceCode TurnEnvelope `json:"source_code" toml:"source_code" mapstructure:"source_code"`
	// Scheduling: a turn that schedules.
	Scheduling TurnEnvelope `json:"scheduling" toml:"scheduling" mapstructure:"scheduling"`
	// ArtifactWrite: a turn that writes a named file.
	ArtifactWrite TurnEnvelope `json:"artifact_write" toml:"artifact_write" mapstructure:"artifact_write"`
	// DirectExecution: a simple task the model does directly.
	DirectExecution TurnEnvelope `json:"direct_execution" toml:"direct_execution" mapstructure:"direct_execution"`
}

// DefaultTurnEnvelopes are the envelope sizes when config sets none. They are the sizes the turn
// policy used as literals before they became settings.
var DefaultTurnEnvelopes = TurnEnvelopesConfig{
	Heavy:             TurnEnvelope{ContextBudget: 8192},
	Standard:          TurnEnvelope{ContextBudget: 8192},
	StandardEarly:     TurnEnvelope{ContextBudget: 4096},
	EarlySessionTurns: DefaultEarlySessionTurns,
	Widened:           TurnEnvelope{ContextBudget: 4096},
	// A light turn gets fewer tools, but the embedder still ranks which ones: the word count of a turn
	// must never decide which capabilities the model sees (2026-11-18: a short "message Zack" turn got
	// no Slack send tool).
	Conversational:    TurnEnvelope{ContextBudget: 1536, MaxTools: 6},
	ContextSetting:    TurnEnvelope{ContextBudget: 1536},
	Inspection:        TurnEnvelope{ContextBudget: 2048, MaxTools: 6},
	Delegation:        TurnEnvelope{ContextBudget: 2048, MaxTools: 8},
	AnalysisAuthoring: TurnEnvelope{ContextBudget: 2048, MaxTools: 8},
	WebRead:           TurnEnvelope{ContextBudget: 2048, MaxTools: 6},
	MemoryAction:      TurnEnvelope{ContextBudget: 2048, MaxTools: 8},
	SourceCode:        TurnEnvelope{ContextBudget: 3072, MaxTools: 8},
	Scheduling:        TurnEnvelope{ContextBudget: 2048, MaxTools: 4},
	ArtifactWrite:     TurnEnvelope{ContextBudget: 2048, MaxTools: 6},
	DirectExecution:   TurnEnvelope{ContextBudget: 2048, MaxTools: 6},
}

// DefaultEarlySessionTurns is how many turns of a session get the early standard envelope.
const DefaultEarlySessionTurns = 3

func (e TurnEnvelope) orDefault(def TurnEnvelope) TurnEnvelope {
	return TurnEnvelope{ContextBudget: orDefault(e.ContextBudget, def.ContextBudget), MaxTools: orDefault(e.MaxTools, def.MaxTools)}
}

// Resolved returns the envelopes with every unset key at its default.
func (c TurnEnvelopesConfig) Resolved() TurnEnvelopesConfig {
	d := DefaultTurnEnvelopes
	return TurnEnvelopesConfig{
		Heavy:             c.Heavy.orDefault(d.Heavy),
		Standard:          c.Standard.orDefault(d.Standard),
		StandardEarly:     c.StandardEarly.orDefault(d.StandardEarly),
		EarlySessionTurns: orDefault(c.EarlySessionTurns, d.EarlySessionTurns),
		Widened:           c.Widened.orDefault(d.Widened),
		Conversational:    c.Conversational.orDefault(d.Conversational),
		ContextSetting:    c.ContextSetting.orDefault(d.ContextSetting),
		Inspection:        c.Inspection.orDefault(d.Inspection),
		Delegation:        c.Delegation.orDefault(d.Delegation),
		AnalysisAuthoring: c.AnalysisAuthoring.orDefault(d.AnalysisAuthoring),
		WebRead:           c.WebRead.orDefault(d.WebRead),
		MemoryAction:      c.MemoryAction.orDefault(d.MemoryAction),
		SourceCode:        c.SourceCode.orDefault(d.SourceCode),
		Scheduling:        c.Scheduling.orDefault(d.Scheduling),
		ArtifactWrite:     c.ArtifactWrite.orDefault(d.ArtifactWrite),
		DirectExecution:   c.DirectExecution.orDefault(d.DirectExecution),
	}
}

func (c *Config) validateTurnEnvelopes() error {
	t := c.TurnEnvelopes
	if t.EarlySessionTurns < 0 {
		return fmt.Errorf("%w: turn_envelopes.early_session_turns must not be negative", ErrConfig)
	}
	for name, e := range map[string]TurnEnvelope{
		"heavy": t.Heavy, "standard": t.Standard, "standard_early": t.StandardEarly, "widened": t.Widened,
		"conversational": t.Conversational, "context_setting": t.ContextSetting, "inspection": t.Inspection,
		"delegation": t.Delegation, "analysis_authoring": t.AnalysisAuthoring, "web_read": t.WebRead,
		"memory_action": t.MemoryAction, "source_code": t.SourceCode, "scheduling": t.Scheduling,
		"artifact_write": t.ArtifactWrite, "direct_execution": t.DirectExecution,
	} {
		if e.ContextBudget < 0 || e.MaxTools < 0 {
			return fmt.Errorf("%w: turn_envelopes.%s must not be negative", ErrConfig, name)
		}
	}
	return nil
}
