package llm

import (
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/core"
)

// marshalRequest translates the provider-agnostic Request into the provider's wire format.
func (c *Client) marshalRequest(req *Request) ([]byte, error) {
	prepared, err := c.prepareRequest(req, req.Stream)
	if err != nil {
		return nil, err
	}
	return prepared.body, nil
}

func (c *Client) marshalOpenAICompatibleWithMessages(req *Request, msgs []map[string]any) ([]byte, error) {
	payload := map[string]any{
		"model":    req.Model,
		"messages": msgs,
		"stream":   req.Stream,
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
	}
	return json.Marshal(payload)
}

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
