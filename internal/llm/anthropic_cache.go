package llm

import "strings"

const (
	// anthropicMaxCacheBreakpoints is Anthropic's hard limit of 4 cache_control breakpoints per request.
	anthropicMaxCacheBreakpoints = 4
	// anthropicMessageBreakpoints is the maximum number of non-system message breakpoints (system_and_3).
	anthropicMessageBreakpoints = 3
)

func (c *Client) anthropicPromptCachingEnabled() bool {
	if c == nil || c.provider == nil {
		return false
	}
	if c.provider.PromptCaching != nil {
		return *c.provider.PromptCaching
	}
	// Default ON for Anthropic format (KOP-295).
	return c.provider.Format == FormatAnthropic
}

// anthropicCacheControl returns the Anthropic cache_control payload for the configured TTL.
// "1h" sets ttl="1h"; "5m" omits ttl (Anthropic's 5m default); "auto" selects "1h" for
// human-paced interactive sessions and "5m" for machine-paced/background turns.
func (c *Client) anthropicCacheControl(machinePaced bool) map[string]any {
	ttl := ""
	if c != nil && c.provider != nil {
		ttl = strings.ToLower(strings.TrimSpace(c.provider.PromptCacheTTL))
	}
	cc := map[string]any{"type": "ephemeral"}
	switch ttl {
	case "1h":
		cc["ttl"] = "1h"
	case "5m":
		// 5m is Anthropic's default ephemeral TTL.
	default: // "auto" or empty
		if !machinePaced {
			cc["ttl"] = "1h"
		}
	}
	return cc
}

// buildAnthropicSystemAndMessages formats system messages and conversation messages for
// Anthropic's Messages API, applying up to 4 cache_control breakpoints (1 at the end of
// the stable system prefix + up to 3 on the trailing non-system messages) when enabled.
//
// Stability guarantee (KOP-295): when multiple system messages exist, the first system
// message is the stable system prefix and receives the system breakpoint; subsequent
// volatile system blocks (grounding, memory, overlays) are appended AFTER the breakpoint
// as separate content blocks so changes to volatile context never invalidate the stable
// system prefix cache.
func (c *Client) buildAnthropicSystemAndMessages(msgs []map[string]any, cachingEnabled bool, cc map[string]any) (any, []map[string]any) {
	var systemParts []string
	var messages []map[string]any
	for _, m := range msgs {
		role, _ := m["role"].(string)
		content, _ := m["content"].(string)
		if role == "system" {
			if strings.TrimSpace(content) != "" {
				systemParts = append(systemParts, content)
			}
			continue
		}
		messages = append(messages, map[string]any{"role": role, "content": content})
	}

	if !cachingEnabled {
		if len(systemParts) == 0 {
			return nil, messages
		}
		return strings.Join(systemParts, "\n\n"), messages
	}

	breakpointsUsed := 0
	var systemBlocks []map[string]any
	for i, part := range systemParts {
		block := map[string]any{
			"type": "text",
			"text": part,
		}
		// Place the single system cache_control breakpoint on the first (stable) system
		// prefix block so volatile system blocks appended later never move or bust it.
		if i == 0 && breakpointsUsed < anthropicMaxCacheBreakpoints {
			block["cache_control"] = cloneMap(cc)
			breakpointsUsed++
		}
		systemBlocks = append(systemBlocks, block)
	}

	// Mark up to the last 3 non-system messages, staying within the 4-breakpoint cap.
	remaining := anthropicMaxCacheBreakpoints - breakpointsUsed
	if remaining > anthropicMessageBreakpoints {
		remaining = anthropicMessageBreakpoints
	}
	for i := len(messages) - 1; i >= 0 && remaining > 0; i-- {
		content, _ := messages[i]["content"].(string)
		if strings.TrimSpace(content) == "" {
			continue
		}
		messages[i]["content"] = []map[string]any{
			{
				"type":          "text",
				"text":          content,
				"cache_control": cloneMap(cc),
			},
		}
		remaining--
	}

	if len(systemBlocks) == 0 {
		return nil, messages
	}
	return systemBlocks, messages
}

func cloneMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
