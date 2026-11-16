// Code organization: part of package core, split from config_types.go by responsibility to honor the ~500-line cap.
package core

// ApprovalsConfig controls human-in-the-loop tool gating.
type ApprovalsConfig struct {
	// Enabled is human-in-the-loop tool gating. (gates `async`)
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// GatedTools is tools requiring approval. (with `enabled`)
	GatedTools []string `json:"gated_tools" toml:"gated_tools" mapstructure:"gated_tools"`
	// BlockedTools is tools always blocked.
	BlockedTools []string `json:"blocked_tools" toml:"blocked_tools" mapstructure:"blocked_tools"`
	// TimeoutSeconds is approval wait timeout. (with `enabled`)
	TimeoutSeconds int `json:"timeout_seconds" toml:"timeout_seconds" mapstructure:"timeout_seconds"`
	// Async switches gated-tool approval from the synchronous block (the turn goroutine
	// waits on ApprovalManager.Wait) to yield-resume: the turn SUSPENDS at the gated call
	// (freeing the goroutine, surviving a daemon restart) and a reconciler resumes it once
	// the operator approves. Default false keeps the synchronous model. Requires Enabled.
	Async bool `json:"async" toml:"async" mapstructure:"async"`
	// Rules decide per CALL rather than per tool name. gated_tools and blocked_tools can only
	// say "always" or "never" for a whole tool, so an operator who wants approval for mail to an
	// outside address has to gate every message, including the internal ones. A rule matches one
	// field of the call's arguments against a regular expression and chooses ask, allow or deny.
	Rules []ApprovalRule `json:"rules,omitempty" toml:"rules" mapstructure:"rules"`
	// Approvers are the operator ids that may approve or deny a request. Empty (the default) lets
	// every operator decide. A decision from an operator outside the list is refused and recorded,
	// and the request stays pending.
	Approvers []string `json:"approvers,omitempty" toml:"approvers" mapstructure:"approvers"`
}

// ApprovalRule is one argument-aware approval decision. See ApprovalsConfig.Rules.
type ApprovalRule struct {
	// Name labels the rule in the approval row and in the diagnostics. Empty gets "rules[i]".
	Name string `json:"name,omitempty" toml:"name" mapstructure:"name"`
	// Tool is the tool name the rule applies to. Required.
	Tool string `json:"tool" toml:"tool" mapstructure:"tool"`
	// Field is a top-level key of the call's JSON arguments, matched the way encoding/json matches
	// it: exactly first, then ignoring case. A string value matches the pattern directly. For a
	// list of strings, "ask" and "deny" match when ANY element matches, and "allow" requires EVERY
	// element to match (an empty list matches nothing). Arguments the framework cannot read gate an
	// "ask" or "deny" rule and never satisfy an "allow" rule.
	Field string `json:"field" toml:"field" mapstructure:"field"`
	// Pattern is a Go regular expression tested against the field value. It is not anchored, so
	// "@example\\.com$" matches a suffix and "." matches everything.
	Pattern string `json:"pattern" toml:"pattern" mapstructure:"pattern"`
	// Action is "ask" (require approval), "allow" (run without approval even when the tool is in
	// gated_tools) or "deny" (refuse the call). Required.
	Action string `json:"action" toml:"action" mapstructure:"action"`
}
