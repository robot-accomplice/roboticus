package llm

import (
	"roboticus/internal/textutil"
	"strings"
)

const (
	ContextKindSystem           = "system"
	ContextKindTools            = "tools"
	ContextKindMemory           = "memory"
	ContextKindMemoryIndex      = "memory_index"
	ContextKindToolCatalog      = "tool_catalog"
	ContextKindLessons          = "lessons"
	ContextKindDynamicGrounding = "dynamic_grounding"
	ContextKindAmbient          = "ambient"
	ContextKindExecutionOverlay = "execution_overlay"
	ContextKindReflection       = "reflection"
	ContextKindTopicSummary     = "topic_summary"
	ContextKindHistory          = "history"
	ContextKindCurrentUser      = "current_user"
	ContextKindUnused           = "unused"
)

// ContextFootprint is the request-shaped token attribution artifact consumed by
// RCA and dashboard context-pressure views. Counts are approximate but owned by
// the final llm.Request, not reconstructed from incomplete UI/session state.
type ContextFootprint struct {
	TokenBudget     int                                 `json:"token_budget"`
	UsedTokens      int                                 `json:"used_tokens"`
	UnusedTokens    int                                 `json:"unused_tokens"`
	OverheadTokens  int                                 `json:"overhead_tokens"`
	OverheadPercent float64                             `json:"overhead_pct"`
	Categories      map[string]int                      `json:"categories"`
	Details         map[string][]ContextFootprintDetail `json:"details,omitempty"`
}

type ContextFootprintDetail struct {
	Kind    string `json:"kind"`
	Role    string `json:"role,omitempty"`
	Name    string `json:"name,omitempty"`
	Tokens  int    `json:"tokens"`
	Preview string `json:"preview,omitempty"`
}

// RequestContextFootprint attributes request tokens by explicit ContextKind.
// Unknown conversational messages fall back to history, and unknown system
// messages fall back to system so older callers remain diagnostically useful.
func RequestContextFootprint(req *Request) ContextFootprint {
	fp := ContextFootprint{
		TokenBudget: req.ContextBudget,
		Categories:  make(map[string]int),
		Details:     make(map[string][]ContextFootprintDetail),
	}
	for _, msg := range req.Messages {
		text := messageTextForFootprint(msg)
		tokens := EstimateTokens(text)
		if tokens == 0 && (len(msg.ToolCalls) > 0 || msg.ToolCallID != "") {
			tokens = 1
		}
		kind := normalizeContextKind(msg.ContextKind, msg.Role)
		fp.Categories[kind] += tokens
		fp.Details[kind] = append(fp.Details[kind], contextDetailsForMessage(kind, msg, text, tokens)...)
		fp.UsedTokens += tokens
	}
	toolTokens := 0
	for _, detail := range toolDefinitionDetails(req.Tools) {
		toolTokens += detail.Tokens
		fp.Details[ContextKindTools] = append(fp.Details[ContextKindTools], detail)
	}
	fp.Categories[ContextKindTools] += toolTokens
	fp.UsedTokens += toolTokens
	if fp.TokenBudget <= 0 {
		fp.TokenBudget = fp.UsedTokens
	}
	fp.UnusedTokens = fp.TokenBudget - fp.UsedTokens
	if fp.UnusedTokens < 0 {
		fp.UnusedTokens = 0
	}
	fp.Categories[ContextKindUnused] = fp.UnusedTokens
	if fp.UnusedTokens > 0 {
		fp.Details[ContextKindUnused] = []ContextFootprintDetail{{
			Kind:    "unused_budget",
			Tokens:  fp.UnusedTokens,
			Preview: "Available context budget not consumed by this request.",
		}}
	}
	currentUser := fp.Categories[ContextKindCurrentUser]
	fp.OverheadTokens = fp.UsedTokens - currentUser
	if fp.OverheadTokens < 0 {
		fp.OverheadTokens = 0
	}
	if fp.TokenBudget > 0 {
		fp.OverheadPercent = float64(fp.OverheadTokens) / float64(fp.TokenBudget)
	}
	return fp
}

func contextDetailsForMessage(kind string, msg Message, text string, tokens int) []ContextFootprintDetail {
	if kind == ContextKindSystem && strings.EqualFold(msg.Role, "system") {
		return systemPromptSectionDetails(text, tokens)
	}
	return []ContextFootprintDetail{{
		Kind:    "message",
		Role:    msg.Role,
		Name:    msg.Name,
		Tokens:  tokens,
		Preview: boundedPreview(text, 240),
	}}
}

func messageTextForFootprint(msg Message) string {
	if len(msg.ContentParts) == 0 {
		return msg.Content
	}
	var b strings.Builder
	for _, part := range msg.ContentParts {
		if strings.TrimSpace(part.Text) == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(part.Text)
	}
	if b.Len() == 0 {
		return msg.Content
	}
	return b.String()
}

func normalizeContextKind(kind, role string) string {
	switch strings.TrimSpace(strings.ToLower(kind)) {
	case ContextKindSystem, ContextKindTools, ContextKindMemory, ContextKindMemoryIndex,
		ContextKindToolCatalog, ContextKindLessons, ContextKindDynamicGrounding, ContextKindAmbient, ContextKindExecutionOverlay, ContextKindReflection,
		ContextKindTopicSummary, ContextKindHistory, ContextKindCurrentUser:
		return strings.TrimSpace(strings.ToLower(kind))
	}
	if strings.EqualFold(role, "system") {
		return ContextKindSystem
	}
	return ContextKindHistory
}

func systemPromptSectionDetails(text string, totalTokens int) []ContextFootprintDetail {
	text = strings.TrimSpace(text)
	if text == "" {
		return []ContextFootprintDetail{{
			Kind:   "system_section",
			Name:   "System",
			Tokens: totalTokens,
		}}
	}
	type section struct {
		name string
		text string
	}
	sections := make([]section, 0, 8)
	var currentName string
	var current strings.Builder
	flush := func() {
		part := strings.TrimSpace(current.String())
		if part == "" {
			current.Reset()
			return
		}
		name := strings.TrimSpace(currentName)
		if name == "" {
			name = classifySystemPreamble(part)
		}
		sections = append(sections, section{name: name, text: part})
		current.Reset()
	}
	for _, line := range strings.Split(text, "\n") {
		if name, ok := systemPromptHeadingName(line); ok {
			flush()
			currentName = name
			current.WriteString(line)
			current.WriteByte('\n')
			continue
		}
		current.WriteString(line)
		current.WriteByte('\n')
	}
	flush()
	if len(sections) <= 1 {
		return []ContextFootprintDetail{{
			Kind:    "message",
			Role:    "system",
			Name:    "System",
			Tokens:  totalTokens,
			Preview: boundedPreview(text, 240),
		}}
	}
	details := make([]ContextFootprintDetail, 0, len(sections))
	for _, sec := range sections {
		details = append(details, ContextFootprintDetail{
			Kind:    "system_section",
			Role:    "system",
			Name:    sec.name,
			Tokens:  EstimateTokens(sec.text),
			Preview: boundedPreview(sec.text, 240),
		})
	}
	return details
}

func systemPromptHeadingName(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "#") {
		return "", false
	}
	level := 0
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	if level > 2 {
		return "", false
	}
	trimmed = strings.TrimLeft(trimmed, "#")
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" {
		return "", false
	}
	if idx := strings.Index(trimmed, "{"); idx >= 0 {
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	if idx := strings.Index(trimmed, " - "); idx >= 0 {
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	return normalizeSystemSectionName(trimmed), true
}

func classifySystemPreamble(text string) string {
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "you are"):
		return "Agent Header"
	case strings.Contains(lower, "personality") || strings.Contains(lower, "voice"):
		return "System Preamble: Identity"
	case strings.Contains(lower, "trust_boundary") || strings.Contains(lower, "boundary:"):
		return "Trust Boundaries"
	default:
		return "System Preamble"
	}
}

func normalizeSystemSectionName(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "immutable user-agent contract") || strings.Contains(lower, "framework rules") || strings.Contains(lower, "platform"):
		return "FIRMWARE: Immutable User-Agent Contract"
	case strings.Contains(lower, "voice"):
		return "OS: Voice Profile"
	case strings.Contains(lower, "identity") || strings.Contains(lower, "personality"):
		return "OS: Identity"
	case strings.Contains(lower, "operator"):
		return "OPERATOR: Context"
	case strings.Contains(lower, "directive"):
		return "DIRECTIVES: Active Directives"
	case strings.Contains(lower, "tool"):
		return "Tool Use Rules"
	case strings.Contains(lower, "runtime"):
		return "Runtime Context"
	case strings.Contains(lower, "inspection") || strings.Contains(lower, "target"):
		return "Inspection Target"
	case strings.Contains(lower, "memory"):
		return "Memory Instructions"
	case strings.Contains(lower, "safety") || strings.Contains(lower, "policy"):
		return "Safety / Policy"
	case strings.Contains(lower, "reflect"):
		return "Reflection Instructions"
	default:
		return name
	}
}

func toolDefinitionDetails(tools []ToolDef) []ContextFootprintDetail {
	details := make([]ContextFootprintDetail, 0, len(tools))
	for _, td := range tools {
		text := td.Function.Name + "\n" + td.Function.Description + "\n" + string(td.Function.Parameters)
		details = append(details, ContextFootprintDetail{
			Kind:    "tool",
			Name:    td.Function.Name,
			Tokens:  EstimateTokens(text),
			Preview: boundedPreview(td.Function.Description, 240),
		})
	}
	return details
}

func boundedPreview(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if limit <= 0 || len(text) <= limit {
		return text
	}
	if limit <= 3 {
		return textutil.TruncateBytes(text, limit)
	}
	return textutil.TruncateBytesWithSuffix(text, limit, "...")
}
