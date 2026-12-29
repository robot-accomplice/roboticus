package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/rs/zerolog/log"
)

// wirePrefixEventType records, for every request sent to a local server, where its body first
// differs from the previous request sent to the same server. A llama.cpp server reuses its saved
// prompt only up to that point and re-reads the rest (on a hybrid model, from the last checkpoint
// before it), so this is the recorded cause of a slow prompt read. It compares the bytes on the
// wire, after the client rewrote the messages for the provider, and it compares across turns and
// callers (think, reflect, auxiliary calls), which the agent-side prefix check cannot.
const wirePrefixEventType = "wire_prefix_checked"

// wirePrefixQuoteBytes bounds the text quoted on each side of the first changed byte: enough to name
// the message part that changed, small enough that the record stays a pointer, not a prompt copy.
const (
	wirePrefixQuoteBefore = 40
	wirePrefixQuoteAfter  = 120
)

type wireSnapshot struct {
	messages []json.RawMessage
	tools    json.RawMessage
}

var (
	wirePrefixMu   sync.Mutex
	wirePrefixLast = map[string]wireSnapshot{} // keyed by request URL: one entry per server
)

// recordWirePrefix compares body with the previous body sent to serverURL and records the result.
// Only local providers are compared: their prompt cache is the one the engine can keep warm.
func (c *Client) recordWirePrefix(ctx context.Context, serverURL string, body []byte) {
	if c == nil || c.provider == nil || !c.provider.IsLocal {
		return
	}
	var wire struct {
		Messages []json.RawMessage `json:"messages"`
		Tools    json.RawMessage   `json:"tools"`
	}
	if err := json.Unmarshal(body, &wire); err != nil || len(wire.Messages) == 0 {
		return
	}
	wirePrefixMu.Lock()
	prev, seen := wirePrefixLast[serverURL]
	wirePrefixLast[serverURL] = wireSnapshot{messages: wire.Messages, tools: wire.Tools}
	wirePrefixMu.Unlock()
	if !seen {
		return
	}

	details := compareWire(prev, wire.Messages, wire.Tools)
	details["provider"] = c.provider.Name
	if obs := InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent(wirePrefixEventType, "info", "request compared with the previous request to this server",
			"Recorded where this request first differs from the previous request sent to the same local server. The server re-reads the prompt from about that point.",
			details)
	}
	ev := log.Info()
	for k, v := range details {
		ev = ev.Interface(k, v)
	}
	ev.Msg("llm wire prefix: request compared with the previous request to this server")
}

func compareWire(prev wireSnapshot, messages []json.RawMessage, tools json.RawMessage) map[string]any {
	prevAll, newAll := joinRaw(prev.messages), joinRaw(messages)
	toolsChanged := !bytes.Equal(prev.tools, tools)
	details := map[string]any{
		"previous_messages": len(prev.messages),
		"messages":          len(messages),
		"previous_bytes":    len(prevAll),
		"bytes":             len(newAll),
		"tools_changed":     toolsChanged,
	}
	diverged, common := -1, 0
	for i, m := range prev.messages {
		if i >= len(messages) || !bytes.Equal(m, messages[i]) {
			diverged = i
			if i < len(messages) {
				common += commonPrefixLen(m, messages[i])
			}
			break
		}
		common += len(m)
	}
	lostBytes := max(0, len(prevAll)-common)
	reusePct := 100
	if len(prevAll) > 0 {
		reusePct = (common * 100) / len(prevAll)
	}
	details["append_only"] = diverged < 0 && !toolsChanged
	details["diverged_message"] = diverged
	details["common_prefix_bytes"] = common
	details["lost_prefix_bytes"] = lostBytes
	details["prefix_reuse_pct"] = reusePct
	details["diff_cause"] = classifyWirePrefixDiff(diverged, len(prev.messages), common, toolsChanged)
	if diverged < 0 {
		return details
	}
	if diverged < len(messages) {
		var head struct {
			Role string `json:"role"`
		}
		_ = json.Unmarshal(messages[diverged], &head)
		details["diverged_role"] = head.Role
	}
	details["around_previous"] = quoteAround(prevAll, common)
	details["around_new"] = quoteAround(newAll, common)
	return details
}

const wirePrefixInterleavedCallerMaxCommonBytes = 64

// classifyWirePrefixDiff names the primary cause of a KV-cache prefix break so
// operators can group cache misses in SQL without hand-parsing text snippets.
func classifyWirePrefixDiff(diverged, prevMsgCount, commonBytes int, toolsChanged bool) string {
	if diverged < 0 {
		if toolsChanged {
			return "tools_changed"
		}
		return "append_only"
	}
	if diverged == 0 && commonBytes < wirePrefixInterleavedCallerMaxCommonBytes {
		return "interleaved_caller_eviction"
	}
	if toolsChanged {
		return "tools_changed"
	}
	if diverged == 0 {
		return "system_prompt_changed"
	}
	if diverged == prevMsgCount-1 {
		return "tail_overlay_replaced"
	}
	return "mid_history_changed"
}

func joinRaw(msgs []json.RawMessage) []byte {
	var out []byte
	for _, m := range msgs {
		out = append(out, m...)
	}
	return out
}

func commonPrefixLen(a, b []byte) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

func quoteAround(b []byte, at int) string {
	start, end := max(0, at-wirePrefixQuoteBefore), min(len(b), at+wirePrefixQuoteAfter)
	if start >= end {
		return ""
	}
	return strings.ToValidUTF8(string(b[start:end]), "")
}
