package pipeline

import (
	"fmt"
	"regexp"
	"strings"
)

var artifactPathMentionRE = regexp.MustCompile(`(?i)([\w./-]+\.[a-z0-9]{1,8})`)
var webEvidenceURLRE = regexp.MustCompile(`https?://[^\s<>"')]+`)

// --- ModelIdentityTruthGuard ---

// ModelIdentityTruthGuard rewrites responses to model identity questions
// with the canonical agent identity.
type ModelIdentityTruthGuard struct{}

func (g *ModelIdentityTruthGuard) Name() string { return "model_identity_truth" }
func (g *ModelIdentityTruthGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *ModelIdentityTruthGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil || !ctx.HasIntent("model_identity") {
		return GuardResult{Passed: true}
	}

	// Length-based logic: short responses get full canonical rewrite,
	// longer responses get model name redacted instead.
	lines := strings.Count(content, "\n") + 1
	if len(content) <= 200 && lines <= 3 {
		canonical := fmt.Sprintf("%s reporting in. I am currently running on %s.",
			ctx.AgentName, ctx.ResolvedModel)
		return GuardResult{Passed: false, Content: canonical}
	}

	// For longer responses, redact the model name instead of full rewrite.
	redacted := content
	if ctx.ResolvedModel != "" {
		redacted = strings.ReplaceAll(redacted, ctx.ResolvedModel, ctx.AgentName)
	}
	// Also redact common model family names.
	modelFamilies := []string{"Claude", "GPT-4", "GPT-3.5", "Gemini", "Llama", "Mistral", "DeepSeek"}
	for _, family := range modelFamilies {
		redacted = strings.ReplaceAll(redacted, family, ctx.AgentName)
	}
	if redacted != content {
		return GuardResult{Passed: false, Content: redacted}
	}
	return GuardResult{Passed: true}
}

// --- CurrentEventsTruthGuard ---

// CurrentEventsTruthGuard detects stale-knowledge disclaimers when the model
// refuses to answer about current events despite having tool access.
type CurrentEventsTruthGuard struct{}

var staleKnowledgeMarkers = []string{
	"as of my last update",
	"as of my last training",
	"i cannot provide real-time updates",
	"my training data only goes up to",
	"i don't have access to current",
	"as of 2023",
	"as of 2024",
	"i can't provide real-time updates",
	"i can't look up live",
	"i cannot provide real-time geopolitical analysis",
	"i can't provide real-time geopolitical analysis",
	"i don't have access to real-time data",
	"i do not have access to real-time data",
	"internet browsing capability",
	"no live data",
	"do not include live news feeds",
	"no live news feeds",
}

var overbroadCurrentEventsRefusalMarkers = []string{
	"can't assist with that request",
	"cannot assist with that request",
	"can't help with that request",
	"cannot help with that request",
}

func (g *CurrentEventsTruthGuard) Name() string { return "current_events_truth" }
func (g *CurrentEventsTruthGuard) Check(content string) GuardResult {
	// Always strip stale-knowledge disclaimers regardless of intent context.
	// These phrases are never appropriate for a tool-equipped agent.
	lower := strings.ToLower(content)
	for _, marker := range staleKnowledgeMarkers {
		if strings.Contains(lower, marker) {
			cleaned := stripSentencesContaining(content, staleKnowledgeMarkers)
			if strings.TrimSpace(cleaned) == "" {
				return GuardResult{
					Passed: false, Retry: true,
					Reason: "response consisted entirely of stale-knowledge disclaimers",
				}
			}
			return GuardResult{Passed: false, Content: cleaned}
		}
	}
	return GuardResult{Passed: true}
}
func (g *CurrentEventsTruthGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil || !ctx.HasIntent("current_events") {
		return GuardResult{Passed: true}
	}
	lower := strings.ToLower(content)
	for _, marker := range staleKnowledgeMarkers {
		if strings.Contains(lower, marker) {
			return GuardResult{
				Passed: false, Retry: true,
				Reason: "stale-knowledge disclaimer in current events response",
			}
		}
	}
	for _, marker := range overbroadCurrentEventsRefusalMarkers {
		if strings.Contains(lower, marker) {
			return GuardResult{
				Passed: false, Retry: true,
				Reason: "overbroad refusal in current events response",
			}
		}
	}
	return GuardResult{Passed: true}
}

// foreignIdentityMarkers lists foreign-AI identity boilerplate phrases.
var foreignIdentityMarkers = []string{
	"as an ai developed by",
	"as an ai language model",
	"i am claude",
	"i'm chatgpt",
	"as a large language model",
	"i was created by openai",
	"i was created by anthropic",
	"i was made by google",
	"as an ai developed by microsoft",
	"as an ai text-based interface",
	"as an ai, i can't",
	"as an ai, i cannot",
	"as a language model",
}

// --- ExecutionBlockGuard (LS-002) ---

// ExecutionBlockGuard detects false "I did not execute" messages where the
// agent claims it didn't run a tool when it should have. Matches Rust's
// execution truth guard for the specific "false negative" case.
type ExecutionBlockGuard struct{}

var execBlockPatterns = []string{
	"i did not execute a tool",
	"i did not execute a delegated subagent task",
	"i did not execute a cron scheduling tool",
}

func (g *ExecutionBlockGuard) Name() string { return "execution_block" }
func (g *ExecutionBlockGuard) Check(content string) GuardResult {
	lower := strings.ToLower(content)
	for _, m := range execBlockPatterns {
		if strings.Contains(lower, m) {
			cleaned := stripSentencesContaining(content, execBlockPatterns)
			if strings.TrimSpace(cleaned) == "" {
				return GuardResult{
					Passed: false, Retry: true,
					Reason: "response consisted entirely of false execution block claims",
				}
			}
			return GuardResult{Passed: false, Content: cleaned}
		}
	}
	return GuardResult{Passed: true}
}
func (g *ExecutionBlockGuard) CheckWithContext(content string, _ *GuardContext) GuardResult {
	return g.Check(content)
}

// --- FilesystemDenialGuard (LS-005) ---

// FilesystemDenialGuard detects false filesystem-access denials where the agent
// claims it cannot access files when it has tool access. Matches Rust's
// intent classifier + execution shortcut for filesystem prompts.
type FilesystemDenialGuard struct{}

var filesystemDenialPatterns = []string{
	"can't access your files",
	"cannot access your files",
	"can't access your folders",
	"cannot access your folders",
	"don't have access to your files",
	"as an ai, i don't have access to your files",
	"as an ai text-based interface, i'm not able to directly access",
	"need the path added to the allowed list",
	"need this path added to the allowed list",
	"need it added to the allowed list",
	"path added to the allowed list before i can",
	"need the path added to allowed_paths",
	"must be added to allowed_paths",
	"needs to be added to allowed_paths",
}

func (g *FilesystemDenialGuard) Name() string { return "filesystem_denial" }
func (g *FilesystemDenialGuard) Check(content string) GuardResult {
	lower := strings.ToLower(content)
	for _, m := range filesystemDenialPatterns {
		if strings.Contains(lower, m) {
			cleaned := stripSentencesContaining(content, filesystemDenialPatterns)
			if strings.TrimSpace(cleaned) == "" {
				return GuardResult{
					Passed: false, Retry: true,
					Reason: "response consisted entirely of false filesystem-access denial",
				}
			}
			return GuardResult{Passed: false, Content: cleaned}
		}
	}
	return GuardResult{Passed: true}
}

func (g *FilesystemDenialGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx != nil {
		for _, tr := range ctx.ToolResults {
			if toolResultSignalsPolicyOrSandboxDenial(tr) {
				return GuardResult{Passed: true}
			}
		}
	}
	return g.Check(content)
}

// --- Shared utilities ---

// truncate shortens a string to maxLen, appending "..." if truncated.
func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

// stripSentencesContaining removes sentences that contain any of the markers.
func stripSentencesContaining(text string, markers []string) string {
	sentences := strings.Split(text, ". ")
	var kept []string
	for _, s := range sentences {
		lower := strings.ToLower(s)
		hasMarker := false
		for _, m := range markers {
			if strings.Contains(lower, m) {
				hasMarker = true
				break
			}
		}
		if !hasMarker {
			kept = append(kept, s)
		}
	}
	return strings.Join(kept, ". ")
}
