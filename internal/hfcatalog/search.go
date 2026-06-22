// Package hfcatalog provides read-only HuggingFace discovery for the dashboard
// Models page: search the public HF model index for GGUF models so a user can pick
// one to install into the bundled runtime. It performs only unauthenticated GET
// requests against the public API; install (download + SHA verification) is handled
// separately through the existing GGUF provisioning path.
package hfcatalog

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const apiModels = "https://huggingface.co/api/models"

// Model is a single HF search hit (a GGUF-tagged repository).
type Model struct {
	Repo      string `json:"repo"`
	Downloads int    `json:"downloads"`
	Likes     int    `json:"likes"`
}

// Search returns GGUF-tagged HF models matching query, most-downloaded first. It is
// read-only (public API, no auth). limit is clamped to [1,50].
func Search(ctx context.Context, client *http.Client, query string, limit int) ([]Model, error) {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	if limit <= 0 || limit > 50 {
		limit = 24
	}
	q := url.Values{}
	q.Set("search", query)
	q.Set("filter", "gguf")
	q.Set("sort", "downloads")
	q.Set("direction", "-1")
	q.Set("limit", strconv.Itoa(limit))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiModels+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("huggingface search: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("huggingface search returned status %d", resp.StatusCode)
	}

	var raw []struct {
		ID        string `json:"id"`
		Downloads int    `json:"downloads"`
		Likes     int    `json:"likes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode huggingface response: %w", err)
	}
	out := make([]Model, 0, len(raw))
	for _, m := range raw {
		if m.ID == "" {
			continue
		}
		out = append(out, Model{Repo: m.ID, Downloads: m.Downloads, Likes: m.Likes})
	}
	return out, nil
}
