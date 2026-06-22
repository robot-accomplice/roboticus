// Code organization: part of package llm, split from client.go (~500-line cap).

package llm

import (
	"fmt"
	"net/http"
	neturl "net/url"
	"strings"
)

// chatURL returns the full URL for the chat completions endpoint.
// When AuthMode is "query", the API key is appended as a query parameter.
func (c *Client) chatURL() string {
	return c.requestURL("", false)
}

// endpointKind classifies which wire ENDPOINT an APIFormat is routed to. It is
// the single source for the format->endpoint decision: requestURL derives the
// HTTP path from it, and the serializer<->endpoint coherency test
// (tool_message_normalization_matrix_test.go) derives each endpoint's required
// tool wire shape from it. Anything that needs "which endpoint does this format
// hit" must go through endpointKindForFormat, not re-type the switch.
type endpointKind string

const (
	// endpointOpenAIChat is the OpenAI-compatible /v1/chat/completions endpoint
	// (FormatOpenAI, FormatOllama). Its tool contract: assistant tool_calls with
	// function.arguments as a JSON STRING, and tool-result messages keyed by
	// tool_call_id. Rust standardizes on /v1/chat/completions for all such
	// providers including Ollama.
	endpointOpenAIChat endpointKind = "openai_chat_completions"
	// endpointOpenAIResponses is the OpenAI Responses /v1/responses endpoint
	// (FormatOpenAIResponses). It shares the OpenAI-compatible message normalizer
	// (string args + tool_call_id) at the normalization boundary.
	endpointOpenAIResponses endpointKind = "openai_responses"
	// endpointAnthropicMessages is the Anthropic /v1/messages endpoint. Tool
	// history is flattened to text transcripts; no structured tool fields.
	endpointAnthropicMessages endpointKind = "anthropic_messages"
	// endpointGoogleGenerate is the Google generateContent endpoint. Tool history
	// is flattened to text transcripts; no structured tool fields.
	endpointGoogleGenerate endpointKind = "google_generate_content"
)

// endpointKindForFormat returns the endpoint an APIFormat routes to. requestURL
// and the coherency test both consult this so the format->endpoint mapping has a
// single source.
func endpointKindForFormat(format APIFormat) endpointKind {
	switch format {
	case FormatAnthropic:
		return endpointAnthropicMessages
	case FormatGoogle:
		return endpointGoogleGenerate
	case FormatOpenAIResponses:
		return endpointOpenAIResponses
	default:
		// FormatOpenAI, FormatOllama, and all others use the OpenAI-compatible
		// /v1/chat/completions endpoint.
		return endpointOpenAIChat
	}
}

func (c *Client) requestURL(model string, stream bool) string {
	path := c.provider.ChatPath
	if path == "" {
		switch endpointKindForFormat(c.provider.Format) {
		case endpointAnthropicMessages:
			path = "/v1/messages"
		case endpointGoogleGenerate:
			path = c.googleGeneratePath(model, stream)
		case endpointOpenAIResponses:
			path = "/v1/responses"
		default:
			path = "/v1/chat/completions"
		}
	}
	url := strings.TrimRight(c.provider.URL, "/") + path

	// Query-parameter authentication: append API key to URL (RFC 3986 encoded).
	if c.provider.AuthMode == "query" && c.apiKey != "" {
		encoded := pctEncodeQueryValue(c.apiKey)
		if strings.Contains(url, "?") {
			url += "&api_key=" + encoded
		} else {
			url += "?api_key=" + encoded
		}
	}

	return url
}

func (c *Client) googleGeneratePath(model string, stream bool) string {
	model = strings.TrimSpace(model)
	model = strings.TrimPrefix(model, "google/")
	model = strings.TrimPrefix(model, "models/")
	if model == "" {
		model = "gemini-pro"
	}
	action := "generateContent"
	if stream {
		action = "streamGenerateContent"
	}
	path := "/v1beta/models/" + neturl.PathEscape(model) + ":" + action
	if stream {
		path += "?alt=sse"
	}
	return path
}

// setHeaders adds authentication and content-type headers.
// When AuthMode is "query", authentication is handled in chatURL instead.
func (c *Client) setHeaders(req *http.Request) {
	req.Header.Set("Content-Type", "application/json")

	if c.apiKey != "" && c.provider.AuthMode != "query" {
		authHeader := c.provider.AuthHeader
		if authHeader == "" {
			switch c.provider.Format {
			case FormatAnthropic:
				authHeader = "x-api-key"
			case FormatGoogle:
				authHeader = "x-goog-api-key"
			default:
				authHeader = "Authorization"
			}
		}
		if authHeader == "Authorization" {
			req.Header.Set(authHeader, "Bearer "+c.apiKey)
		} else {
			req.Header.Set(authHeader, c.apiKey)
		}
	}

	if c.provider.Format == FormatAnthropic {
		req.Header.Set("anthropic-version", "2023-06-01")
	}

	for k, v := range c.provider.ExtraHeaders {
		req.Header.Set(k, v)
	}
}

// pctEncodeQueryValue encodes a string for use as a URL query parameter value
// following RFC 3986 unreserved characters. Matches Rust's percent-encode.
func pctEncodeQueryValue(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if isUnreserved(c) {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// isUnreserved returns true for RFC 3986 unreserved characters: A-Z a-z 0-9 - _ . ~
func isUnreserved(c byte) bool {
	return (c >= 'A' && c <= 'Z') ||
		(c >= 'a' && c <= 'z') ||
		(c >= '0' && c <= '9') ||
		c == '-' || c == '_' || c == '.' || c == '~'
}
