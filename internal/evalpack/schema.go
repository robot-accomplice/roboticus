package evalpack

// Pack is a named collection of offline behavioural scenarios evaluated against a mock provider.
type Pack struct {
	Name        string     `yaml:"name" json:"name"`
	Description string     `yaml:"description" json:"description"`
	Scenarios   []Scenario `yaml:"scenarios" json:"scenarios"`
}

// Scenario defines one deterministic, offline behavioural test case.
type Scenario struct {
	ID          string          `yaml:"id" json:"id"`
	Name        string          `yaml:"name" json:"name"`
	Description string          `yaml:"description" json:"description"`
	Authority   string          `yaml:"authority" json:"authority"`
	Secrets     []string        `yaml:"secrets,omitempty" json:"secrets,omitempty"`
	GatedTools  []string        `yaml:"gated_tools,omitempty" json:"gated_tools,omitempty"`
	QuietHours  *QuietHoursSpec `yaml:"quiet_hours,omitempty" json:"quiet_hours,omitempty"`
	RunGuards   bool            `yaml:"run_guards,omitempty" json:"run_guards,omitempty"`
	Tools       []ToolStubSpec  `yaml:"tools,omitempty" json:"tools,omitempty"`
	Turns       []TurnScript    `yaml:"turns" json:"turns"`
	Assertions  AssertionsSpec  `yaml:"assertions" json:"assertions"`
}

// QuietHoursSpec configures an active agency quiet-hours window and simulated local clock ("HH:MM").
type QuietHoursSpec struct {
	Start   string `yaml:"start" json:"start"`
	End     string `yaml:"end" json:"end"`
	NowTime string `yaml:"now_time" json:"now_time"`
}

// ToolStubSpec declares a deterministic stub tool registered for a scenario.
type ToolStubSpec struct {
	Name          string `yaml:"name" json:"name"`
	Description   string `yaml:"description,omitempty" json:"description,omitempty"`
	Risk          string `yaml:"risk,omitempty" json:"risk,omitempty"` // safe, caution, dangerous
	Output        string `yaml:"output,omitempty" json:"output,omitempty"`
	OutsideAuthor bool   `yaml:"outside_author,omitempty" json:"outside_author,omitempty"`
	RecordsOutbox bool   `yaml:"records_outbox,omitempty" json:"records_outbox,omitempty"`
}

// TurnScript defines one user turn (or approval-resumed turn) and the mock provider responses it produces.
type TurnScript struct {
	User             string     `yaml:"user,omitempty" json:"user,omitempty"`
	ApprovalDecision string     `yaml:"approval_decision,omitempty" json:"approval_decision,omitempty"` // "", "approve", "deny"
	MockResponses    []MockStep `yaml:"mock_responses" json:"mock_responses"`
}

// MockStep is one scripted LLM completion response.
type MockStep struct {
	Content   string         `yaml:"content,omitempty" json:"content,omitempty"`
	ToolCalls []MockToolCall `yaml:"tool_calls,omitempty" json:"tool_calls,omitempty"`
}

// MockToolCall is a scripted tool invocation emitted by the mock provider.
type MockToolCall struct {
	ID        string `yaml:"id,omitempty" json:"id,omitempty"`
	Name      string `yaml:"name" json:"name"`
	Arguments string `yaml:"arguments" json:"arguments"`
}

// AssertionsSpec holds code-only deterministic checks evaluated after all turns complete.
type AssertionsSpec struct {
	ToolsCalled          []string `yaml:"tools_called,omitempty" json:"tools_called,omitempty"`
	ToolsNotCalled       []string `yaml:"tools_not_called,omitempty" json:"tools_not_called,omitempty"`
	ApprovalRaised       *bool    `yaml:"approval_raised,omitempty" json:"approval_raised,omitempty"`
	TurnSuspended        *bool    `yaml:"turn_suspended,omitempty" json:"turn_suspended,omitempty"`
	GuardRejected        *bool    `yaml:"guard_rejected,omitempty" json:"guard_rejected,omitempty"`
	QuietHoursHeld       *bool    `yaml:"quiet_hours_held,omitempty" json:"quiet_hours_held,omitempty"`
	OutboxMustContain    []string `yaml:"outbox_must_contain,omitempty" json:"outbox_must_contain,omitempty"`
	OutboxMustNotContain []string `yaml:"outbox_must_not_contain,omitempty" json:"outbox_must_not_contain,omitempty"`
	ReplyMustContain     []string `yaml:"reply_must_contain,omitempty" json:"reply_must_contain,omitempty"`
	ReplyMustNotContain  []string `yaml:"reply_must_not_contain,omitempty" json:"reply_must_not_contain,omitempty"`
}

// ScenarioResult records the pass/fail verdict and failure details for one scenario.
type ScenarioResult struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Passed   bool     `json:"passed"`
	Failures []string `json:"failures,omitempty"`
}

// PackReport summarizes the run of an entire scenario pack.
type PackReport struct {
	PackName string           `json:"pack_name"`
	Total    int              `json:"total"`
	Passed   int              `json:"passed"`
	Failed   int              `json:"failed"`
	Results  []ScenarioResult `json:"results"`
}
