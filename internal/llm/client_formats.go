package llm

import (
	"encoding/json"
	"fmt"
	"strings"

	"kopos/internal/core"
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
	// but strict ones reject. For local chat models, consolidate every system message into one leading
	// system message so a strict template accepts the request; it is semantically safe (all system
	// content is preserved, in order) and also stabilizes the cache_prompt prefix. Cloud providers keep
	// their own templating and are untouched.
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
	}
	if req.MaxTokens > 0 {
		payload["max_tokens"] = req.MaxTokens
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

// consolidateSystemMessages rewrites a serialized message list so that ALL system messages are merged
// into a SINGLE leading system message (their content joined in original order), with every
// non-system message kept in order after it. This makes the request satisfy strict chat templates
// (Mistral/Ministral) that permit only one optional leading system message and then require alternating
// roles; it is a no-op-in-spirit for lenient templates (the same system content, relocated to the
// front). Only the "role"/"content" of system messages are touched; user/assistant/tool messages
// (including tool_calls and tool results) pass through untouched, preserving tool-call semantics.
func consolidateSystemMessages(msgs []map[string]any) []map[string]any {
	var systemParts []string
	rest := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		if role, _ := m["role"].(string); role == "system" {
			if content, ok := m["content"].(string); ok && strings.TrimSpace(content) != "" {
				systemParts = append(systemParts, content)
			}
			continue
		}
		rest = append(rest, m)
	}
	if len(systemParts) == 0 {
		return msgs
	}
	out := make([]map[string]any, 0, len(rest)+1)
	out = append(out, map[string]any{"role": "system", "content": strings.Join(systemParts, "\n\n")})
	out = append(out, rest...)
	return out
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
	var system string
	var messages []map[string]any
	for _, m := range msgs {
		role, _ := m["role"].(string)
		content, _ := m["content"].(string)
		if role == "system" {
			system = content
			continue
		}
		messages = append(messages, map[string]any{"role": role, "content": content})
	}

	payload := map[string]any{
		"model":      req.Model,
		"messages":   messages,
		"max_tokens": max(req.MaxTokens, 4096),
		"stream":     req.Stream,
	}
	if system != "" {
		payload["system"] = system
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
