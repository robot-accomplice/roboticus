package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ProbeOllamaVersion queries the ollama /api/version endpoint. baseURL is the
// provider URL (e.g. http://127.0.0.1:11434). It is used by the embedder-check
// release gate and daemon startup to detect runtime drift: the behavioral guard
// floors are calibrated against a specific ollama runtime, and an auto-update can
// silently shift nomic-embed-text output (2026-06-06 RCA: 0.24.0 -> 0.30.6 broke
// a calibrated floor).
func ProbeOllamaVersion(ctx context.Context, baseURL string) (string, error) {
	url := strings.TrimRight(baseURL, "/") + "/api/version"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	cl := &http.Client{Timeout: 5 * time.Second}
	resp, err := cl.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ollama /api/version returned %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", err
	}
	return parseOllamaVersionJSON(body)
}

func parseOllamaVersionJSON(b []byte) (string, error) {
	var v struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return "", err
	}
	if strings.TrimSpace(v.Version) == "" {
		return "", fmt.Errorf("no version in ollama /api/version response")
	}
	return v.Version, nil
}
