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

func (c *Client) requestURL(model string, stream bool) string {
	path := c.provider.ChatPath
	if path == "" {
		switch c.provider.Format {
		case FormatAnthropic:
			path = "/v1/messages"
		case FormatGoogle:
			path = c.googleGeneratePath(model, stream)
		case FormatOpenAIResponses:
			path = "/v1/responses"
		default:
			// FormatOpenAI, FormatOllama, and all others use OpenAI-compatible endpoint.
			// Rust standardizes on /v1/chat/completions for all providers including Ollama.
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
