// Code organization: part of package llm, split from client_formats.go (~500-line cap).

package llm

import (
	"encoding/json"
	"fmt"
	"io"
	"roboticus/internal/core"
	"net/http"
	"strings"
)

func (c *Client) marshalOpenAIResponsesWithMessages(req *Request, msgs []map[string]any) ([]byte, error) {
	input := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		item := map[string]any{
			"role":    m["role"],
			"content": openAIResponsesContent(m["content"]),
		}
		input = append(input, item)
	}

	payload := map[string]any{
		"model": req.Model,
		"input": input,
	}
	if req.MaxTokens > 0 {
		payload["max_output_tokens"] = req.MaxTokens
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
	if req.Stream {
		payload["stream"] = true
	}
	return json.Marshal(payload)
}

func (c *Client) openAICompatibleToolChoice(choice ToolChoice, model string) string {
	switch choice {
	case ToolChoiceNone:
		return string(ToolChoiceNone)
	case ToolChoiceRequired:
		providerRejects := c.provider != nil && (c.provider.Format == FormatOllama || c.provider.Behavior.RejectRequiredToolChoice)
		if providerRejects || modelRejectsRequiredToolChoice(model) {
			return string(ToolChoiceAuto)
		}
		return string(ToolChoiceRequired)
	default:
		return string(ToolChoiceAuto)
	}
}

// modelRejectsRequiredToolChoice reports whether tool_choice=required must be
// downgraded to auto before the request is sent. Reasoner/"thinking" models
// (deepseek-reasoner, *-r1, the OpenAI o1/o3 family, and moonshot's kimi k2
// family) reject it at the API boundary — deepseek/o-series say "does not support
// this tool_choice"; moonshot returns 400 "tool_choice 'required' is incompatible
// with thinking enabled" because kimi runs with thinking on. AI21 Jamba accepts
// required on the wire but returns prose with tool_calls=0 (observed via
// openrouter/ai21/jamba-large-1.7 during models exercise). Sending required to
// any of these is a framework-built invalid request: they can still call tools
// under auto, just not under a forced choice. This models a real, stable
// model-class capability, parallel to modelSupportsTools.
func modelRejectsRequiredToolChoice(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if strings.Contains(m, "reasoner") || strings.Contains(m, "-r1") || strings.Contains(m, "kimi") || strings.Contains(m, "jamba") {
		return true
	}
	base := m
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	return base == "o1" || base == "o3" ||
		strings.HasPrefix(base, "o1-") || strings.HasPrefix(base, "o3-")
}

func openAIResponsesContent(content any) any {
	parts, ok := content.([]map[string]any)
	if !ok {
		return content
	}
	out := make([]map[string]any, 0, len(parts))
	for _, part := range parts {
		switch part["type"] {
		case "text":
			out = append(out, map[string]any{"type": "input_text", "text": part["text"]})
		case "image_url":
			if image, ok := part["image_url"].(map[string]any); ok {
				item := map[string]any{"type": "input_image", "image_url": image["url"]}
				if detail, ok := image["detail"].(string); ok && detail != "" {
					item["detail"] = detail
				}
				out = append(out, item)
			}
		default:
			out = append(out, part)
		}
	}
	return out
}

// unmarshalOpenAIResponsesResponse parses an OpenAI Responses API response.
func (c *Client) unmarshalOpenAIResponsesResponse(data []byte) (*Response, error) {
	var raw struct {
		ID     string `json:"id"`
		Model  string `json:"model"`
		Status string `json:"status"`
		Output []struct {
			Type    string `json:"type"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content,omitempty"`
		} `json:"output"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, core.WrapError(core.ErrLLM, "failed to parse OpenAI Responses response", err)
	}

	var content string
	for _, out := range raw.Output {
		if out.Type == "message" {
			for _, c := range out.Content {
				if c.Type == "output_text" {
					content += c.Text
				}
			}
		}
	}

	finishReason := "stop"
	if raw.Status == "incomplete" {
		finishReason = "length"
	}

	return &Response{
		ID:           raw.ID,
		Model:        raw.Model,
		Content:      content,
		FinishReason: finishReason,
		Usage: Usage{
			InputTokens:  raw.Usage.InputTokens,
			OutputTokens: raw.Usage.OutputTokens,
		},
	}, nil
}

// parseErrorResponse reads an error body and returns a categorized error.
func (c *Client) parseErrorResponse(resp *http.Response) error {
	body, _ := io.ReadAll(resp.Body)
	return c.parseErrorResponseBody(resp.StatusCode, body)
}

func (c *Client) parseErrorResponseBody(statusCode int, body []byte) error {
	bodyStr := string(body)
	msg := fmt.Sprintf("provider %s: %s", c.provider.Name, bodyStr)

	// Some providers (e.g. Moonshot) return 429 for billing/quota exhaustion
	// instead of 402. Detect these by inspecting the error body.
	isBillingError := statusCode == 402 ||
		strings.Contains(bodyStr, "credit exhausted") ||
		strings.Contains(bodyStr, "credits exhausted") ||
		strings.Contains(bodyStr, "insufficient balance") ||
		strings.Contains(bodyStr, "insufficient_quota") ||
		strings.Contains(bodyStr, "exceeded_current_quota") ||
		strings.Contains(bodyStr, "exceeded quota") ||
		strings.Contains(bodyStr, "current quota") ||
		strings.Contains(bodyStr, "no tokens left") ||
		strings.Contains(bodyStr, "account_suspended") ||
		strings.Contains(bodyStr, "billing")

	// Context-window overflow: providers reject these (usually 400) with a
	// distinctive body. Classify into ErrContextCapacity so the user-facing
	// failure presenter can attribute the failure to its actual source rather
	// than a generic LLM error.
	lowerBody := strings.ToLower(bodyStr)
	isContextCapacityError := strings.Contains(lowerBody, "context length") ||
		strings.Contains(lowerBody, "context window") ||
		strings.Contains(lowerBody, "context_length_exceeded") ||
		strings.Contains(lowerBody, "maximum context") ||
		strings.Contains(lowerBody, "too many tokens") ||
		strings.Contains(lowerBody, "reduce the length") ||
		// llama.cpp / the bundled chat host signature (F14): a prompt larger than
		// --ctx-size is rejected with this distinctive body, e.g. "request (8416
		// tokens) exceeds the available context size (8192 tokens)". Without these
		// it fell through to a generic ErrLLM ("no meaningful response after 2
		// attempts"), wrongly blaming the model for an oversized request.
		strings.Contains(lowerBody, "exceed_context_size") ||
		strings.Contains(lowerBody, "exceeds the available context size")

	switch {
	case isBillingError:
		return core.NewError(core.ErrCreditExhausted, msg)
	case statusCode == 429:
		return core.NewError(core.ErrRateLimited, msg)
	case statusCode == 401 || statusCode == 403:
		return core.NewError(core.ErrUnauthorized, msg)
	case isContextCapacityError:
		return core.NewError(core.ErrContextCapacity, msg)
	default:
		return core.NewError(core.ErrLLM,
			fmt.Sprintf("provider %s returned %d: %s", c.provider.Name, statusCode, bodyStr))
	}
}
