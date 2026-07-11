package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// ProbeBundledChatModel queries the bundled chat sidecar's OpenAI-compatible /v1/models
// endpoint for the model it is ACTUALLY serving, so status and reporting can reflect
// reality rather than the configured expectation. The sidecar reuses an already-
// provisioned GGUF across restarts, so what it serves can differ from the current config
// or floor — and the point of de-obfuscation is that the operator sees what is really
// loaded, not what the config implies. Returns ("", false) when the sidecar is
// unreachable or returns no model within the timeout, so callers fall back to the
// configured model name.
func ProbeBundledChatModel(ctx context.Context, baseURL string, timeout time.Duration) (string, bool) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return "", false
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v1/models", nil)
	if err != nil {
		return "", false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	// llama-server's OpenAI-compatible /v1/models returns {"data":[{"id":"<gguf>"}]}.
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", false
	}
	for _, m := range body.Data {
		if id := strings.TrimSpace(m.ID); id != "" {
			return id, true
		}
	}
	return "", false
}
