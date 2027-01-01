// Code organization: part of package policy, split from engine.go (~500-line cap).
package policy

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/pathargs"
)

// --- Rule: Authority Level Gating ---

type authorityRule struct{}

func (r *authorityRule) Name() string  { return "authority" }
func (r *authorityRule) Priority() int { return 1 }

func (r *authorityRule) Evaluate(req *ToolCallRequest, reg *tools.Registry) DecisionResult {
	if reg == nil {
		return Allow()
	}
	tool := reg.Get(req.ToolName)
	if tool == nil {
		return Allow() // unknown tool handled elsewhere
	}

	return EvaluateAuthority(req.Authority, tool.Risk())
}

// EvaluateAuthority applies the single canonical authority-vs-risk matrix shared by
// both the LLM tool-dispatch policy engine (authorityRule) and direct pipeline stages.
func EvaluateAuthority(authority core.AuthorityLevel, risk tools.RiskLevel) DecisionResult {
	switch {
	case risk == tools.RiskForbidden && authority != core.AuthorityOperator:
		return Deny("authority", "forbidden tools require operator authority")
	case risk == tools.RiskDangerous && authority < core.AuthoritySelfGenerated:
		return Deny("authority", "dangerous tools require self-generated or higher authority")
	case risk == tools.RiskCaution && authority < core.AuthorityPeer:
		return Deny("authority", "caution tools require peer or higher authority")
	default:
		return Allow()
	}
}

// EvaluateDirectStage evaluates whether a short-circuit pipeline stage may run for a turn.
// It shares operatorOnlyRule and EvaluateAuthority with the LLM tool loop and additionally
// enforces ReadOnlyToolSurface so mutating direct stages (risk > RiskSafe) cannot bypass
// read-only confinement on autonomous or preset-restricted turns (#451).
func EvaluateDirectStage(claim *core.SecurityClaim, risk tools.RiskLevel, readOnlySurface bool) DecisionResult {
	if claim.InstructionRefused() {
		return (&operatorOnlyRule{}).Evaluate(&ToolCallRequest{SecurityClaim: claim}, nil)
	}
	if readOnlySurface && risk > tools.RiskSafe {
		return Deny("read_only_surface", "mutating direct stages are blocked on read-only turns")
	}
	var authority core.AuthorityLevel
	if claim != nil {
		authority = claim.Authority
	}
	return EvaluateAuthority(authority, risk)
}

// CheckProtectedPath checks a single path candidate against the policy engine's protected
// path patterns (including operator-only write-protected files like FIRMWARE.toml) and
// traversal rules. Shared by pathProtectionRule and direct file-write stages so direct
// writes cannot bypass .env / roboticus.toml / wallet.json / FIRMWARE.toml protection (#451).
func CheckProtectedPath(candidate string) DecisionResult {
	lower := strings.ToLower(candidate)
	for _, pattern := range protectedPatterns {
		if strings.Contains(lower, pattern) {
			return Deny("path_protection",
				fmt.Sprintf("arguments reference protected path pattern %q", pattern))
		}
	}
	for _, pattern := range writeProtectedPatterns {
		if strings.Contains(lower, pattern) {
			return Deny("path_protection",
				fmt.Sprintf("arguments attempt to modify operator-only file %q", pattern))
		}
	}
	if pathargs.LooksTraversal(candidate) {
		return Deny("path_protection", "path traversal detected")
	}
	return Allow()
}

// --- Rule: Financial Limits ---

type financialRule struct {
	maxAmountCents int64
}

func (r *financialRule) Name() string  { return "financial" }
func (r *financialRule) Priority() int { return 3 }

// Evaluate caps tools that declare a spend (tools.SpendDeclarer). It fails
// closed for them: an amount the tool cannot read, or a negative one, is a
// denial. Undeclared tools are not financial and pass. A nil registry (the
// test-only Engine.Evaluate path) has no declarations, so the rule passes.
func (r *financialRule) Evaluate(req *ToolCallRequest, reg *tools.Registry) DecisionResult {
	if reg == nil {
		return Allow()
	}
	spender, ok := reg.Get(req.ToolName).(tools.SpendDeclarer)
	if !ok {
		return Allow()
	}
	cents, err := spender.SpendCents(req.Arguments)
	if err != nil {
		return Deny("financial", fmt.Sprintf("cannot read the spend amount for %q: %v", req.ToolName, err))
	}
	if cents < 0 {
		return Deny("financial", fmt.Sprintf("spend amount %d cents is negative", cents))
	}
	if cents > r.maxAmountCents {
		return Deny("financial",
			fmt.Sprintf("amount %d cents exceeds limit of %d cents", cents, r.maxAmountCents))
	}
	return Allow()
}

// --- Rule: Path Protection ---

type pathProtectionRule struct {
	workspaceOnly bool
	allowedPaths  []string
}

func (r *pathProtectionRule) Name() string  { return "path_protection" }
func (r *pathProtectionRule) Priority() int { return 4 }

var protectedPatterns = []string{
	".env", ".ssh", "/etc/", "wallet.json", "roboticus.toml",
	"config-overrides.toml",
}

// writeProtectedPatterns are operator-owned files the agent may read for self-awareness
// (e.g., FIRMWARE.toml guardrails) but must never modify via write/edit/shell tools.
// OS.toml is intentionally excluded so the agent can evolve its own personality/voice.
var writeProtectedPatterns = []string{
	"firmware.toml",
}

func (r *pathProtectionRule) Evaluate(req *ToolCallRequest, reg *tools.Registry) DecisionResult {
	candidates := pathProtectionCandidates(req)
	// A declared write sink: its destination is inspected whatever its shape, and a call with no
	// destination is denied. The shape filter in pathargs.Candidates drops a value with a line
	// break or past MaxValueLen, but the sink still writes it, and "a\n/../.env" cleans to .env.
	if sink := tools.FileWriteSinkFor(reg, req.ToolName); sink != nil {
		dest := sink.WriteDestination(req.Arguments)
		if strings.TrimSpace(dest) == "" {
			return Deny("path_protection", "write destination cannot be determined from the arguments")
		}
		candidates = append(candidates, dest)
	}
	scanned := candidates
	// A shell payload is exempt from the shape test: it is not a path, it CONTAINS paths, and a
	// heredoc or a long pipeline fails the length and line-break bounds while still naming a
	// protected file. It is scanned for protected patterns but NOT given to the workspace_only
	// absolute-path check below, where "bash /usr/bin/ls" would otherwise be denied.
	payload := pathProtectionShellPayload(req)
	if payload != "" {
		const maxScannedInitCap = 4096
		initCap := len(candidates)
		if initCap < 0 {
			initCap = 0
		} else if initCap > maxScannedInitCap {
			initCap = maxScannedInitCap
		}
		scanned = make([]string, 0, initCap+1)
		scanned = append(scanned, candidates...)
		scanned = append(scanned, payload)
	}

	// Patterns in the OUTER loop so the denial reason is the same on every run. Argument values
	// arrive from a Go map, whose iteration order is random, so a candidate-first loop reported a
	// different pattern each time two protected paths appeared in one call, and the recorded
	// reason could not be compared across turns.
	for _, pattern := range protectedPatterns {
		for _, candidate := range scanned {
			if strings.Contains(strings.ToLower(candidate), pattern) {
				return Deny("path_protection",
					fmt.Sprintf("arguments reference protected path pattern %q", pattern))
			}
		}
	}
	if !tools.IsReadOnlyExploration(req.ToolName) {
		for _, pattern := range writeProtectedPatterns {
			for _, candidate := range scanned {
				if strings.Contains(strings.ToLower(candidate), pattern) {
					return Deny("path_protection",
						fmt.Sprintf("arguments attempt to modify operator-only file %q", pattern))
				}
			}
		}
	}
	for _, candidate := range scanned {
		if pathargs.LooksTraversal(candidate) {
			return Deny("path_protection", "path traversal detected")
		}
	}

	// Workspace-only enforcement: deny absolute paths not in allowed list and not under /tmp.
	if r.workspaceOnly {
		for _, candidate := range scanned {
			if pathargs.ContainsTilde(candidate) {
				return Deny("path_protection", "home-directory shortcuts (~) are not allowed in workspace_only mode")
			}
		}
		for _, candidate := range candidates {
			// A one-line command is path-shaped, so Candidates returns it too. It is the
			// payload, not a path: keep it out of this check as the comment above requires.
			if payload != "" && candidate == payload {
				continue
			}
			if !pathargs.IsRooted(candidate) {
				continue // relative paths are OK
			}
			if pathargs.Under(candidate, "/tmp") {
				continue // /tmp is always allowed
			}
			allowed := false
			for _, ap := range r.allowedPaths {
				if pathargs.Under(candidate, ap) {
					allowed = true
					break
				}
			}
			if !allowed {
				return Deny("path_protection",
					fmt.Sprintf("absolute path %q not in allowed paths (workspace_only mode)", candidate))
			}
		}
	}

	return Allow()
}

// pathProtectionCandidates returns every argument value that could name a file.
//
// It reads NO list of argument names. The list this rule used to read
// ({"path","root","file","filepath","filename","directory","dir"}) disagreed with write_file and
// edit_file, which resolve their destination from pathargs.FileAliases, so edit_file
// with target_path=.env reached .env with no inspection at all (KOP-203). pathargs.Candidates
// answers from the value's shape instead, so an argument name nobody has thought of is still
// examined.
func pathProtectionCandidates(req *ToolCallRequest) []string {
	if req == nil {
		return nil
	}
	return pathargs.Candidates(req.Arguments)
}

// pathProtectionShellPayload returns the raw command string of a command-payload tool, unfiltered
// by shape. For every other tool it returns "".
func pathProtectionShellPayload(req *ToolCallRequest) string {
	if req == nil || !pathProtectionToolUsesCommandPayload(req.ToolName) {
		return ""
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(req.Arguments), &fields); err != nil {
		return ""
	}
	return pathargs.FirstValue(fields, []string{"command"})
}

func pathProtectionToolUsesCommandPayload(toolName string) bool {
	switch strings.TrimSpace(strings.ToLower(toolName)) {
	case "bash", "shell", "exec", "run_command":
		return true
	default:
		return false
	}
}

// --- Rule: Rate Limiting ---

type rateLimitRule struct {
	mu           sync.Mutex
	maxPerMinute int
	calls        map[string][]time.Time
}

func (r *rateLimitRule) Name() string { return "rate_limit" }

// rateLimitRulePriority puts the rate limit after every other built-in rule (see NewEngine).
const rateLimitRulePriority = 100

func (r *rateLimitRule) Priority() int { return rateLimitRulePriority }

func (r *rateLimitRule) Evaluate(req *ToolCallRequest, _ *tools.Registry) DecisionResult {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.Now()
	cutoff := now.Add(-time.Minute)

	// Prune old entries, and drop every tool with none left, so the map holds only the tools
	// called in the last minute. A model can ask for any tool name.
	for name, times := range r.calls {
		if len(times) == 0 || !times[len(times)-1].After(cutoff) {
			delete(r.calls, name)
		}
	}
	times := r.calls[req.ToolName]
	fresh := times[:0]
	for _, t := range times {
		if t.After(cutoff) {
			fresh = append(fresh, t)
		}
	}

	if len(fresh) >= r.maxPerMinute {
		return Deny("rate_limit",
			fmt.Sprintf("tool %q exceeded %d calls/minute", req.ToolName, r.maxPerMinute))
	}

	r.calls[req.ToolName] = append(fresh, now)
	return Allow()
}

// --- Rule: Validation (injection detection in params) ---

type validationRule struct {
	maxParamBytes int
	bashConfined  bool
}

func (r *validationRule) Name() string  { return "validation" }
func (r *validationRule) Priority() int { return 6 }

var dangerousShellChainPattern = regexp.MustCompile(`(?i);\s*(?:[\w./-]*/)?(?:rm|curl|wget)(?:\s|$)`)

// bashToolName is the shell tool. Its command is shell by design, so shell syntax in it is not an
// injection when the OS sandbox confines what it can write (turn 88e3aa87, 2026-12-05).
const bashToolName = "bash"

// looksLikeShellInjection detects shell syntax in an argument of a tool that is not a shell.
// Allows legitimate pipe/redirect/chain usage.
func looksLikeShellInjection(s string) bool {
	// Shell injection: $ combined with ( or ` or ${ (command substitution).
	if strings.Contains(s, "$(") || strings.Contains(s, "${") || strings.Contains(s, "$`") {
		return true
	}
	// Semicolon chaining only when combined with dangerous commands.
	return dangerousShellChainPattern.MatchString(s)
}

// looksMalicious detects shell injection and path traversal patterns.
func looksMalicious(s string) bool {
	return looksLikeShellInjection(s) || pathargs.LooksTraversal(s)
}

// fileWriteContentExemptTools are file-authoring tools whose content arguments
// carry arbitrary data (such as shell scripts with $(...) or ${...}) rather than
// executable commands (#253).
var fileWriteContentExemptTools = map[string]bool{
	"write_file":     true,
	"edit_file":      true,
	"obsidian_write": true,
	"create_file":    true,
	"append_file":    true,
}

// fileWriteContentFields are argument keys carrying file content rather than paths.
var fileWriteContentFields = map[string]bool{
	"content":     true,
	"text":        true,
	"body":        true,
	"old_string":  true,
	"new_string":  true,
	"old_text":    true,
	"new_text":    true,
	"replacement": true,
}

type validationStringEntry struct {
	key   string
	value string
}

func (r *validationRule) Evaluate(req *ToolCallRequest, _ *tools.Registry) DecisionResult {
	// Size limit.
	if len(req.Arguments) > r.maxParamBytes {
		return Deny("validation",
			fmt.Sprintf("serialized params exceed %d bytes", r.maxParamBytes))
	}

	// Rust parity: extract string values and check each for malicious patterns.
	check := looksMalicious
	if req.ToolName == bashToolName && r.bashConfined {
		check = pathargs.LooksTraversal
	}
	exemptContent := fileWriteContentExemptTools[strings.ToLower(strings.TrimSpace(req.ToolName))]
	for _, entry := range validationStringEntries(req.Arguments) {
		if exemptContent && fileWriteContentFields[strings.ToLower(strings.TrimSpace(entry.key))] {
			// File content is data, not a shell command; path traversal is checked on path fields.
			continue
		}
		if check(entry.value) {
			return Deny("validation",
				"arguments contain potentially malicious pattern (shell injection or path traversal)")
		}
	}

	return Allow()
}

func validationStringEntries(args string) []validationStringEntry {
	var decoded any
	if err := json.Unmarshal([]byte(args), &decoded); err != nil {
		return []validationStringEntry{{value: args}}
	}
	var entries []validationStringEntry
	collectValidationStringEntries("", decoded, &entries)
	return entries
}

func collectValidationStringEntries(key string, value any, entries *[]validationStringEntry) {
	switch v := value.(type) {
	case string:
		if strings.TrimSpace(v) != "" {
			*entries = append(*entries, validationStringEntry{key: key, value: v})
		}
	case []any:
		for _, item := range v {
			collectValidationStringEntries(key, item, entries)
		}
	case map[string]any:
		for k, item := range v {
			collectValidationStringEntries(k, item, entries)
		}
	}
}
