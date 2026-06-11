package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"roboticus/internal/core"
)

// EnsureEmbeddingModel resolves the configured local embedding provider and makes
// sure its model is pulled, pulling it via Ollama's /api/pull when missing. The
// optional onStatus callback receives human-readable progress lines (used by the
// CLI to print and by the API route to log/stream). It errors when the resolved
// provider is not a local Ollama-style endpoint or has no embedding model — cloud
// embedders need no pull. It is the shared implementation behind both
// `roboticus models provision-embedder` and POST /api/models/provision-embedder.
func EnsureEmbeddingModel(ctx context.Context, cfg *core.Config, onStatus func(string)) (provider, model string, err error) {
	name := SelectEmbeddingProvider(cfg)
	if name == "" {
		return "", "", errors.New("no embedding provider configured")
	}
	pc, ok := cfg.Providers[name]
	if !ok {
		return "", "", fmt.Errorf("embedding provider %q is not defined in config", name)
	}
	if !pc.IsLocal {
		return name, pc.EmbeddingModel, fmt.Errorf("embedding provider %q is not local; provisioning only applies to a local embedder", name)
	}
	model = strings.TrimSpace(pc.EmbeddingModel)
	if model == "" {
		return name, "", fmt.Errorf("embedding provider %q has no embedding_model configured", name)
	}
	baseURL := strings.TrimRight(pc.URL, "/")
	if ollamaHasModel(ctx, baseURL, model) {
		emitStatus(onStatus, "already provisioned")
		return name, model, nil
	}
	emitStatus(onStatus, "pulling "+model+" (this may take a few minutes)")
	if err := ollamaPullModel(ctx, baseURL, model, onStatus); err != nil {
		return name, model, fmt.Errorf("pull %s: %w", model, err)
	}
	if !ollamaHasModel(ctx, baseURL, model) {
		return name, model, fmt.Errorf("pull reported complete but %s is still not listed by %s/api/tags", model, baseURL)
	}
	return name, model, nil
}

func emitStatus(onStatus func(string), msg string) {
	if onStatus != nil {
		onStatus(msg)
	}
}

// embedModelMatches treats "nomic-embed-text" and "nomic-embed-text:latest" as
// the same model, since Ollama appends a ":<tag>" the config usually omits.
func embedModelMatches(tag, want string) bool {
	tag = strings.TrimSpace(tag)
	return tag == want || strings.HasPrefix(tag, want+":")
}

func ollamaHasModel(ctx context.Context, baseURL, model string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/tags", nil)
	if err != nil {
		return false
	}
	resp, err := (&http.Client{Timeout: embedTimeout}).Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var data struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if json.NewDecoder(resp.Body).Decode(&data) != nil {
		return false
	}
	for _, m := range data.Models {
		if embedModelMatches(m.Name, model) || embedModelMatches(m.Model, model) {
			return true
		}
	}
	return false
}

// ollamaPullModel streams POST /api/pull and reports status transitions. No
// client timeout is set because a pull can take minutes; cancellation rides on
// ctx instead.
func ollamaPullModel(ctx context.Context, baseURL, model string, onStatus func(string)) error {
	body, _ := json.Marshal(map[string]any{"name": model})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/pull", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ollama pull returned status %d", resp.StatusCode)
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	last := ""
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ev.Error != "" {
			return fmt.Errorf("%s", ev.Error)
		}
		if ev.Status != "" && ev.Status != last {
			last = ev.Status
			emitStatus(onStatus, ev.Status)
		}
	}
	return scanner.Err()
}
