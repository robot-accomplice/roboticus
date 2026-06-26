package llm

import (
	"io"
	"net/http"
	"strings"
	"time"
)

// BundledChatSidecarLoading reports whether the bundled chat sidecar is currently
// LOADING its model — the cold start after a (re)start or upgrade. llama-server
// answers /health with HTTP 503 and a "loading model" / "unavailable" body while the
// multi-GB chat GGUF is read into memory, and only flips to 200 once it can serve. A
// slow first turn against a cold model is NOT a failure, so callers (the failure
// presenter) surface "the model is warming up" instead of a timeout giveup.
//
// Best-effort and fast (2s cap): any transport error or a non-503 response returns
// false (treat as "not loading" — either healthy, or down for a different reason the
// caller attributes elsewhere). Honors ROBOTICUS_CHAT_SIDECAR_PORT like the daemon.
func BundledChatSidecarLoading() bool {
	port := SidecarPortFromEnv(EnvChatSidecarPort, DefaultChatSidecarPort)
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(SidecarHealthURL(port))
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusServiceUnavailable {
		return false
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "loading") || strings.Contains(lower, "unavailable")
}
