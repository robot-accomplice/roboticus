// Code organization: part of package policy, split from engine.go (~500-line cap).
package policy

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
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

	risk := tool.Risk()
	switch {
	case risk == tools.RiskForbidden && req.Authority != core.AuthorityOperator:
		return Deny("authority", "forbidden tools require operator authority")
	case risk == tools.RiskDangerous && req.Authority < core.AuthoritySelfGenerated:
		return Deny("authority", "dangerous tools require self-generated or higher authority")
	case risk == tools.RiskCaution && req.Authority < core.AuthorityPeer:
		return Deny("authority", "caution tools require peer or higher authority")
	}
	return Allow()
}

// --- Rule: Command Safety (block forbidden tools unconditionally from non-operators) ---

type commandSafetyRule struct{}

func (r *commandSafetyRule) Name() string  { return "command_safety" }
func (r *commandSafetyRule) Priority() int { return 2 }

func (r *commandSafetyRule) Evaluate(req *ToolCallRequest, reg *tools.Registry) DecisionResult {
	if reg == nil {
		return Allow()
	}
	tool := reg.Get(req.ToolName)
	if tool == nil {
		return Allow()
	}
	if tool.Risk() == tools.RiskForbidden {
		return Deny("command_safety", fmt.Sprintf("tool %q is classified as forbidden", req.ToolName))
	}
	return Allow()
}

// --- Rule: Financial Limits ---

type financialRule struct {
	maxAmountCents int64
}

func (r *financialRule) Name() string  { return "financial" }
func (r *financialRule) Priority() int { return 3 }

func (r *financialRule) Evaluate(req *ToolCallRequest, _ *tools.Registry) DecisionResult {
	// Parse arguments looking for amount fields.
	var args map[string]json.RawMessage
	if err := json.Unmarshal([]byte(req.Arguments), &args); err != nil {
		return Allow() // not JSON, can't check
	}

	amountKeys := []string{"amount_cents", "amount_dollars", "amount", "dollars", "value"}
	for _, key := range amountKeys {
		raw, ok := args[key]
		if !ok {
			continue
		}
		var amount float64
		if err := json.Unmarshal(raw, &amount); err != nil {
			continue
		}

		// Convert dollars to cents if needed.
		cents := amount
		if key == "amount_dollars" || key == "dollars" {
			cents = amount * 100
		}

		if int64(cents) > r.maxAmountCents {
			return Deny("financial",
				fmt.Sprintf("amount %.0f cents exceeds limit of %d cents", cents, r.maxAmountCents))
		}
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

var tildePathPattern = regexp.MustCompile(`(^|[^A-Za-z0-9_])~(?:/|$)`)

func (r *pathProtectionRule) Evaluate(req *ToolCallRequest, _ *tools.Registry) DecisionResult {
	candidates := pathProtectionCandidates(req)
	for _, candidate := range candidates {
		lower := strings.ToLower(candidate)
		for _, pattern := range protectedPatterns {
			if strings.Contains(lower, pattern) {
				return Deny("path_protection",
					fmt.Sprintf("arguments reference protected path pattern %q", pattern))
			}
		}

		if looksPathTraversalValue(candidate) {
			return Deny("path_protection", "path traversal detected")
		}
	}

	// Workspace-only enforcement: deny absolute paths not in allowed list and not under /tmp.
	if r.workspaceOnly {
		if pathProtectionCandidatesContainTilde(candidates) {
			return Deny("path_protection", "home-directory shortcuts (~) are not allowed in workspace_only mode")
		}

		// Extract potential file paths from arguments.
		var args map[string]json.RawMessage
		if err := json.Unmarshal([]byte(req.Arguments), &args); err == nil {
			pathKeys := []string{"path", "file", "filepath", "filename", "directory", "dir"}
			for _, key := range pathKeys {
				raw, ok := args[key]
				if !ok {
					continue
				}
				var pathVal string
				if err := json.Unmarshal(raw, &pathVal); err != nil {
					continue
				}
				if !strings.HasPrefix(pathVal, "/") {
					continue // relative paths are OK
				}
				if strings.HasPrefix(pathVal, "/tmp") || strings.HasPrefix(pathVal, "/tmp/") {
					continue // /tmp is always allowed
				}
				cleanPath := filepath.Clean(pathVal)
				allowed := false
				for _, ap := range r.allowedPaths {
					cleanAllowed := filepath.Clean(ap)
					if cleanPath == cleanAllowed || strings.HasPrefix(cleanPath, cleanAllowed+string(filepath.Separator)) {
						allowed = true
						break
					}
				}
				if !allowed {
					return Deny("path_protection",
						fmt.Sprintf("absolute path %q not in allowed paths (workspace_only mode)", pathVal))
				}
			}
		}
	}

	return Allow()
}

var pathProtectionArgumentKeys = []string{"path", "root", "file", "filepath", "filename", "directory", "dir"}

func pathProtectionCandidates(req *ToolCallRequest) []string {
	if req == nil {
		return nil
	}
	var args map[string]json.RawMessage
	if err := json.Unmarshal([]byte(req.Arguments), &args); err != nil {
		return []string{req.Arguments}
	}
	candidates := make([]string, 0, len(pathProtectionArgumentKeys)+1)
	for _, key := range pathProtectionArgumentKeys {
		raw, ok := args[key]
		if !ok {
			continue
		}
		var value string
		if err := json.Unmarshal(raw, &value); err == nil && strings.TrimSpace(value) != "" {
			candidates = append(candidates, value)
		}
	}
	if pathProtectionToolUsesCommandPayload(req.ToolName) {
		if raw, ok := args["command"]; ok {
			var command string
			if err := json.Unmarshal(raw, &command); err == nil && strings.TrimSpace(command) != "" {
				candidates = append(candidates, command)
			}
		}
	}
	return candidates
}

func pathProtectionToolUsesCommandPayload(toolName string) bool {
	switch strings.TrimSpace(strings.ToLower(toolName)) {
	case "bash", "shell", "exec", "run_command":
		return true
	default:
		return false
	}
}

func pathProtectionCandidatesContainTilde(candidates []string) bool {
	for _, candidate := range candidates {
		if tildePathPattern.MatchString(candidate) {
			return true
		}
	}
	return false
}

func looksPathTraversalValue(value string) bool {
	cleaned := strings.ReplaceAll(value, "\\", "/")
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") || strings.HasSuffix(cleaned, "/..") {
		return true
	}
	return false
}

// --- Rule: Rate Limiting ---

type rateLimitRule struct {
	mu           sync.Mutex
	maxPerMinute int
	calls        map[string][]time.Time
}

func (r *rateLimitRule) Name() string  { return "rate_limit" }
func (r *rateLimitRule) Priority() int { return 5 }

func (r *rateLimitRule) Evaluate(req *ToolCallRequest, _ *tools.Registry) DecisionResult {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.Now()
	cutoff := now.Add(-time.Minute)

	// Prune old entries.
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
}

func (r *validationRule) Name() string  { return "validation" }
func (r *validationRule) Priority() int { return 6 }

var dangerousShellChainPattern = regexp.MustCompile(`(?i);\s*(?:[\w./-]*/)?(?:rm|curl|wget)(?:\s|$)`)

// looksMalicious detects shell injection and path traversal patterns.
// Rust parity: policy.rs ValidationRule::looks_malicious() — specific compound
// checks, NOT blanket pattern matching. Allows legitimate pipe/redirect/chain usage.
func looksMalicious(s string) bool {
	// Shell injection: $ combined with ( or ` or ${ (command substitution).
	if strings.Contains(s, "$(") || strings.Contains(s, "${") || strings.Contains(s, "$`") {
		return true
	}
	// Semicolon chaining only when combined with dangerous commands.
	if dangerousShellChainPattern.MatchString(s) {
		return true
	}
	if looksPathTraversalValue(s) {
		return true
	}
	return false
}

func (r *validationRule) Evaluate(req *ToolCallRequest, _ *tools.Registry) DecisionResult {
	// Size limit.
	if len(req.Arguments) > r.maxParamBytes {
		return Deny("validation",
			fmt.Sprintf("serialized params exceed %d bytes", r.maxParamBytes))
	}

	// Rust parity: extract string values and check each for malicious patterns.
	for _, value := range validationStringValues(req.Arguments) {
		if looksMalicious(value) {
			return Deny("validation",
				"arguments contain potentially malicious pattern (shell injection or path traversal)")
		}
	}

	return Allow()
}

func validationStringValues(args string) []string {
	var decoded any
	if err := json.Unmarshal([]byte(args), &decoded); err != nil {
		return []string{args}
	}
	var values []string
	collectValidationStringValues(decoded, &values)
	return values
}

func collectValidationStringValues(value any, values *[]string) {
	switch v := value.(type) {
	case string:
		if strings.TrimSpace(v) != "" {
			*values = append(*values, v)
		}
	case []any:
		for _, item := range v {
			collectValidationStringValues(item, values)
		}
	case map[string]any:
		for _, item := range v {
			collectValidationStringValues(item, values)
		}
	}
}
