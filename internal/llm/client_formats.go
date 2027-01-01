package llm

import (
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/core"
)

// serializerKind classifies which wire SERIALIZER marshalRequest uses for an
// APIFormat. It is the single source for the format->serializer decision, the same
// way endpointKindForFormat (client_url.go) is the single source for the
// format->endpoint decision. prepareRequest dispatches on it, and the
// serializer<->endpoint coherency test (format_dispatch_coherency_test.go) pairs
// each serializer against the endpoint each format routes to. A format whose
// serializer and endpoint disagree would marshal one provider's wire shape and
// POST it to a different provider's endpoint; routing BOTH decisions through
// single-source functions makes that divergence a build failure, not a runtime
// HTTP 400.
type serializerKind string

const (
	// serializerOpenAICompatible marshals the OpenAI /v1/chat/completions request
	// shape (FormatOpenAI, FormatOllama, and any format without a dedicated branch).
	serializerOpenAICompatible serializerKind = "openai_compatible"
	// serializerOpenAIResponses marshals the OpenAI Responses /v1/responses shape.
	serializerOpenAIResponses serializerKind = "openai_responses"
	// serializerAnthropic marshals the Anthropic /v1/messages shape.
	serializerAnthropic serializerKind = "anthropic"
	// serializerGoogle marshals the Google generateContent shape.
	serializerGoogle serializerKind = "google"
)

// serializerKindForFormat returns the wire serializer an APIFormat is marshaled
// by. prepareRequest consults it so the format->serializer mapping has a single
// source, mirroring endpointKindForFormat for format->endpoint.
func serializerKindForFormat(format APIFormat) serializerKind {
	switch format {
	case FormatAnthropic:
		return serializerAnthropic
	case FormatGoogle:
		return serializerGoogle
	case FormatOpenAIResponses:
		return serializerOpenAIResponses
	default:
		// FormatOpenAI, FormatOllama, and all others marshal to the
		// OpenAI-compatible /v1/chat/completions wire shape.
		return serializerOpenAICompatible
	}
}

// marshalRequest translates the provider-agnostic Request into the provider's wire format.
func (c *Client) marshalRequest(req *Request) ([]byte, error) {
	prepared, err := c.prepareRequest(req, req.Stream)
	if err != nil {
		return nil, err
	}
	return prepared.body, nil
}

func (c *Client) marshalOpenAICompatibleWithMessages(req *Request, msgs []map[string]any) ([]byte, error) {
	// Strict chat templates (Mistral/Ministral) require a single optional leading system message
	// followed by strictly alternating roles, and return HTTP 400 otherwise ("conversation roles must
	// alternate"). The context builder emits several system messages (a leading system prompt plus a
	// TRAILING system overlay after the conversation), which lenient templates (Qwen, Llama) tolerate
	// but strict ones reject. For local chat models, keep one leading system message and carry the later
	// system content as user-role content at its own position (consolidateSystemMessages says why the
	// position matters for cache_prompt). Cloud providers keep their own templating and are untouched.
	//
	// Only where the running template is NOT proven to accept a trailing system message. On a template
	// that accepts it (Qwen), consolidation moves the trailing overlay -- the turn's restated
	// instruction and its output contract -- in front of the user turn, and that was measured to cost
	// the bundled 3B its literal output contracts (7/10 original order, 0/10 consolidated; v1.7.0 RCA
	// section 8). "Semantically safe" held for the content, not for the model's behaviour.
	if c.provider != nil && c.provider.IsLocal && !trailingSystemProven(c.provider.URL) {
		msgs = consolidateSystemMessages(msgs)
	}
	payload := map[string]any{
		"model":    req.Model,
		"messages": msgs,
		"stream":   req.Stream,
	}
	// cache_prompt asks a llama.cpp server to REUSE the slot's KV cache for the matching
	// prompt prefix instead of re-prefilling the whole prompt every turn. On the bundled
	// local host this is the dominant responsiveness lever (measured: two byte-identical
	// back-to-back requests reused only ~6 tokens → the ~3900-token stable prefix was
	// re-evaluated every turn at ~293 tok/s ≈ 27s of prompt-eval). It is a llama.cpp
	// extension, so it is sent ONLY to a local provider — a cloud OpenAI-compatible API
	// may reject an unknown field. Its reuse only extends as far as the prompt matches
	// byte-for-byte from the front, so it pairs with a stable-prefix message ordering.
	if c.provider != nil && c.provider.IsLocal {
		payload["cache_prompt"] = true
		if req.CacheSlot != nil && *req.CacheSlot >= 0 {
			payload["id_slot"] = *req.CacheSlot
		}
		if req.Stream {
			payload["stream_options"] = map[string]any{"include_usage": true}
		}
		if req.NoReasoning {
			payload["chat_template_kwargs"] = map[string]any{"enable_thinking": false}
		}
	}
	if effort := strings.TrimSpace(req.ReasoningEffort); effort != "" {
		payload["reasoning_effort"] = effort
	}
	if req.MaxTokens > 0 {
		payload["max_tokens"] = req.MaxTokens
	} else if c.provider != nil && c.provider.IsLocal {
		// Bound local generations so a runaway model terminates cleanly with
		// finish_reason=length instead of running until the row/HTTP timeout (#271).
		payload["max_tokens"] = effectiveLocalMaxTokens(req)
	}
	if req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	}
	if len(req.Tools) > 0 {
		tools, err := normalizeOpenAICompatibleToolDefs(req.Tools)
		if err != nil {
			return nil, core.WrapError(core.ErrLLM, "provider tool schema normalization failed", err)
		}
		payload["tools"] = tools
		payload["tool_choice"] = c.openAICompatibleToolChoice(req.ToolChoice, req.Model)
	}
	if len(req.Stop) > 0 {
		payload["stop"] = req.Stop
	} else if c.provider != nil && c.provider.IsLocal {
		// A local llama.cpp / Ollama chat model can emit chat-template turn/EOS control
		// tokens as TEXT past its turn (the same leak StripProviderControlTokens cleans from
		// OUTPUT); stop generation ON them so the agent loop's parse boundary stays clean and
		// the model does not run on into a hallucinated next turn (wasted generation on the
		// single local cognition slot). These markers never appear inside a single legitimate
		// assistant turn, so a model family that doesn't use one simply never trips it (no-op).
		// Local-only, mirroring cache_prompt above; cloud providers apply their own templates
		// and keep the caller's explicit Stop.
		payload["stop"] = localChatStopSequences
	}
	return json.Marshal(payload)
}

// consolidateSystemMessages rewrites a serialized message list so that it has at most ONE system
// message, and that message is first. Strict chat templates (Mistral/Ministral, and the Qwen3.6
// template on loyd) reject a system message anywhere else.
//
// The LEADING run of system messages (the system prompt) becomes that one system message. Every
// LATER system message (an overlay, a reminder, a continuation note) becomes user-role content at
// its own position: it is joined onto the next user message, or onto the user message before it,
// or emitted as its own user message after a tool/assistant message. Only system messages are
// touched; user/assistant/tool messages (tool_calls and tool results too) pass through in order.
//
// Why not merge everything into the leading message (the old shape): a local llama.cpp server
// reuses its KV cache only for the byte-identical PREFIX of the prompt. The later system messages
// change on almost every round of a turn, so merging them into message 0 changed the first message
// of every request and the server re-read the whole prompt each round. KOP-398: a 308 s loyd turn
// lost the cache on 3 of 8 rounds this way (kv_cache_n=0, ~45 s of prompt reprocessing each). It
// also moved the turn's restated instruction in front of the user turn, which cost the bundled 3B
// its output contracts (v1.7.0 RCA section 8). Kept at its position, a note changes only the tail.
func consolidateSystemMessages(msgs []map[string]any) []map[string]any {
	i := 0
	var leading []string
	for ; i < len(msgs); i++ {
		if role, _ := msgs[i]["role"].(string); role != "system" {
			break
		}
		if content, ok := msgs[i]["content"].(string); ok && strings.TrimSpace(content) != "" {
			leading = append(leading, content)
		}
	}
	out := make([]map[string]any, 0, len(msgs))
	if len(leading) > 0 {
		out = append(out, map[string]any{"role": "system", "content": strings.Join(leading, "\n\n")})
	}
	var pending []string
	flush := func() {
		if len(pending) == 0 {
			return
		}
		notes := strings.Join(pending, "\n\n")
		pending = nil
		if n := len(out); n > 0 && out[n-1]["role"] == "user" {
			if content, ok := out[n-1]["content"].(string); ok {
				out[n-1] = withContent(out[n-1], content+"\n\n"+notes)
				return
			}
		}
		out = append(out, map[string]any{"role": "user", "content": notes})
	}
	for _, m := range msgs[i:] {
		role, _ := m["role"].(string)
		if role == "system" {
			if content, ok := m["content"].(string); ok && strings.TrimSpace(content) != "" {
				pending = append(pending, content)
			}
			continue
		}
		if role == "user" && len(pending) > 0 {
			if content, ok := m["content"].(string); ok {
				m = withContent(m, strings.Join(pending, "\n\n")+"\n\n"+content)
				pending = nil
			}
		}
		flush()
		out = append(out, m)
	}
	flush()
	return out
}

// withContent returns a copy of m with its content replaced, so the caller's message is not mutated.
func withContent(m map[string]any, content string) map[string]any {
	c := make(map[string]any, len(m))
	for k, v := range m {
		c[k] = v
	}
	c["content"] = content
	return c
}

// localChatStopSequences are the chat-template turn/EOS control tokens generation stops on
// for a LOCAL chat route (bundled llama.cpp sidecar or local Ollama). It is the union of the
// common instruct families — ChatML (<|im_start|>/<|im_end|>), GPT (<|endoftext|>), Llama
// (</s>) — so it is model-agnostic within the local catalog. It mirrors the agent-side output
// strip list (chatTemplateControlTokens) but is a distinct generation-control concern applied
// at the provider request boundary. Keep it at 4 entries or fewer: that is the OpenAI API
// limit, and strict OpenAI-compatible local servers (Strata) reject a request with more.
var localChatStopSequences = []string{"<|im_start|>", "<|im_end|>", "<|endoftext|>", "</s>"}

func (c *Client) marshalAnthropic(req *Request) ([]byte, error) {
	meta := c.normalizeProviderMessages(req)
	if meta.Disposition == ToolMessageTransformFailed || meta.Disposition == ToolMessageNoQualifiedTransformer {
		return nil, core.NewError(core.ErrLLM, fmt.Sprintf("provider message normalization failed: %s", meta.Reason))
	}
	return c.marshalAnthropicWithMessages(req, meta.Messages)
}

func (c *Client) marshalAnthropicWithMessages(req *Request, msgs []map[string]any) ([]byte, error) {
	cachingEnabled := c.anthropicPromptCachingEnabled()
	var cc map[string]any
	if cachingEnabled {
		cc = c.anthropicCacheControl(false)
	}
	systemVal, messages := c.buildAnthropicSystemAndMessages(msgs, cachingEnabled, cc)

	payload := map[string]any{
		"model":      req.Model,
		"messages":   messages,
		"max_tokens": max(req.MaxTokens, 4096),
		"stream":     req.Stream,
	}
	if systemVal != nil {
		payload["system"] = systemVal
	}
	if req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	}
	if len(req.Tools) > 0 {
		var tools []map[string]any
		for _, t := range req.Tools {
			tools = append(tools, map[string]any{
				"name":         t.Function.Name,
				"description":  t.Function.Description,
				"input_schema": json.RawMessage(t.Function.Parameters),
			})
		}
		payload["tools"] = tools
	}
	return json.Marshal(payload)
}

func (c *Client) marshalGoogleWithMessages(req *Request, msgs []map[string]any) ([]byte, error) {
	var systemParts []string
	var contents []map[string]any
	for _, m := range msgs {
		role, _ := m["role"].(string)
		content, _ := m["content"].(string)
		if role == "system" {
			systemParts = append(systemParts, content)
			continue
		}
		if role == "assistant" {
			role = "model"
		}
		contents = append(contents, map[string]any{
			"role":  role,
			"parts": []map[string]any{{"text": content}},
		})
	}
	payload := map[string]any{"contents": contents}
	if len(systemParts) > 0 {
		payload["systemInstruction"] = map[string]any{
			"parts": []map[string]any{{"text": strings.Join(systemParts, "\n")}},
		}
	}
	if req.MaxTokens > 0 {
		payload["generationConfig"] = map[string]any{"maxOutputTokens": req.MaxTokens}
	}
	if len(req.Tools) > 0 {
		var funcDecls []map[string]any
		for _, t := range req.Tools {
			decl := map[string]any{
				"name":        t.Function.Name,
				"description": t.Function.Description,
			}
			if len(t.Function.Parameters) > 0 {
				var params any
				if err := json.Unmarshal(t.Function.Parameters, &params); err == nil {
					decl["parameters"] = params
				}
			}
			funcDecls = append(funcDecls, decl)
		}
		payload["tools"] = []map[string]any{{"functionDeclarations": funcDecls}}
	}
	return json.Marshal(payload)
}

const defaultLocalMaxTokens = 8192

// effectiveLocalMaxTokens derives the local provider's max_tokens cap from the
// remaining space in the model's context window (window - prompt - safety margin)
// via CompletionBudgetForWindow (#361). When the context window is unknown (0),
// it falls back to defaultLocalMaxTokens. An explicit req.MaxTokens always wins.
func effectiveLocalMaxTokens(req *Request) int {
	if req != nil && req.MaxTokens > 0 {
		return req.MaxTokens
	}
	if req != nil && req.ContextWindow > 0 {
		promptTokens := req.PromptTokens
		if promptTokens <= 0 {
			promptTokens = RequestTokens(req)
		}
		if budget := CompletionBudgetForWindow(req.ContextWindow, promptTokens); budget > 0 {
			return budget
		}
	}
	return defaultLocalMaxTokens
}
