// Code organization: part of package policy, split from engine.go (~500-line cap).
package policy

import (
	"fmt"
	"strings"

	"roboticus/internal/agent/tools"
	"roboticus/internal/security"
)

// A financial-drain rule lived here and was removed in v1.7.0 (KOP-193 (#441)). It was never
// registered in NewEngine, from introduction onward, so it never ran. Registering it as
// written was not an option: it substring-matched the raw argument JSON, so a web search
// for "how to drain a radiator", a file write containing "sweep the floor", and an email
// whose subject mentioned transfer_all were all denied in a measured probe, 4 of 4 benign
// calls. Argument-text sniffing is the wrong instrument for this, and there is no
// agent-facing money-moving tool for it to gate: fund operations are agent-absent by
// design. The financial rule (engine_rules.go) now applies only to tools that declare a spend
// through tools.SpendDeclarer, and fails closed for them (KOP-193).

// --- Rule: Config Protection ---

// configProtectionRule prevents write tools from modifying protected config
// files that contain sensitive fields (API keys, tokens, secrets, etc.).
type configProtectionRule struct{}

func (r *configProtectionRule) Name() string  { return "config_protection" }
func (r *configProtectionRule) Priority() int { return 7 }

// configCommandTools are the command-payload tools that can modify files. File-writing tools are
// not listed here: they declare tools.FileWriteSink, so edit_file is covered with write_file
// (KOP-203) and a new sink is covered without an edit to this rule.
var configCommandTools = map[string]bool{
	"bash":       true,
	"run_script": true,
}

func (r *configProtectionRule) Evaluate(req *ToolCallRequest, reg *tools.Registry) DecisionResult {
	if !configCommandTools[req.ToolName] && tools.FileWriteSinkFor(reg, req.ToolName) == nil {
		return Allow()
	}

	lowerArgs := strings.ToLower(req.Arguments)

	// Check if arguments reference a config file.
	if !security.ReferencesProtectedConfigFile(lowerArgs) {
		return Allow()
	}

	if pattern, matched := security.MatchProtectedConfigPattern(lowerArgs); matched {
		return Deny("config_protection",
			fmt.Sprintf("write to config file references protected field %q", pattern))
	}

	return Allow()
}
