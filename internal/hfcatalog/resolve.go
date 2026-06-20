package hfcatalog

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// ResolvedGGUF is a fully-pinned GGUF file resolved from an arbitrary HF repo: the
// immutable commit revision + the Git-LFS content SHA256, ready to hand to the
// existing GGUF provisioning path (tamper-evident, reproducible).
type ResolvedGGUF struct {
	Repo     string `json:"repo"`
	Revision string `json:"revision"`
	File     string `json:"file"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
	Quant    string `json:"quant,omitempty"`
}

// Resolve picks the best GGUF file in a repo (preferring Q4_K_M, the bundled
// standard) and resolves it to an immutable, SHA-pinned spec via the public HF API:
// the model's current commit sha + the file's Git-LFS oid (content SHA256) and size.
// Read-only (no auth). It errors if the repo has no GGUF, or the chosen file is not
// LFS-backed (no content hash to verify against).
func Resolve(ctx context.Context, client *http.Client, repo string) (ResolvedGGUF, error) {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	if repo == "" {
		return ResolvedGGUF{}, fmt.Errorf("repo is required")
	}

	var info struct {
		SHA string `json:"sha"`
	}
	if err := getJSON(ctx, client, "https://huggingface.co/api/models/"+repo, &info); err != nil {
		return ResolvedGGUF{}, fmt.Errorf("huggingface model info: %w", err)
	}
	if info.SHA == "" {
		return ResolvedGGUF{}, fmt.Errorf("huggingface repo %q has no resolvable commit", repo)
	}

	var tree []struct {
		Path string `json:"path"`
		Size int64  `json:"size"`
		Type string `json:"type"`
		LFS  *struct {
			OID  string `json:"oid"`
			Size int64  `json:"size"`
		} `json:"lfs"`
	}
	if err := getJSON(ctx, client, "https://huggingface.co/api/models/"+repo+"/tree/"+info.SHA+"?recursive=true", &tree); err != nil {
		return ResolvedGGUF{}, fmt.Errorf("huggingface file tree: %w", err)
	}

	type cand struct {
		path string
		size int64
		oid  string
	}
	var ggufs []cand
	for _, f := range tree {
		if f.Type == "directory" || !strings.HasSuffix(strings.ToLower(f.Path), ".gguf") {
			continue
		}
		oid, size := "", f.Size
		if f.LFS != nil {
			oid, size = f.LFS.OID, f.LFS.Size
		}
		ggufs = append(ggufs, cand{path: f.Path, size: size, oid: oid})
	}
	if len(ggufs) == 0 {
		return ResolvedGGUF{}, fmt.Errorf("repo %q contains no GGUF files", repo)
	}

	// Prefer the bundled-standard quant, then any Q4, else the first GGUF.
	pick := ggufs[0]
	for _, pref := range []string{"q4_k_m", "q4_k", "q4"} {
		matched := false
		for _, g := range ggufs {
			if strings.Contains(strings.ToLower(g.path), pref) {
				pick, matched = g, true
				break
			}
		}
		if matched {
			break
		}
	}
	if pick.oid == "" {
		return ResolvedGGUF{}, fmt.Errorf("GGUF %q in %q is not LFS-backed (no content hash to verify)", pick.path, repo)
	}

	return ResolvedGGUF{
		Repo:     repo,
		Revision: info.SHA,
		File:     pick.path,
		SHA256:   pick.oid,
		Size:     pick.size,
		Quant:    extractQuant(pick.path),
	}, nil
}

func getJSON(ctx context.Context, client *http.Client, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// extractQuant pulls a human quant label (e.g. Q4_K_M) out of a GGUF filename.
func extractQuant(file string) string {
	upper := strings.ToUpper(file)
	for _, q := range []string{"Q4_K_M", "Q4_K_S", "Q5_K_M", "Q5_K_S", "Q8_0", "Q6_K", "Q4_0", "Q3_K_M", "F16"} {
		if strings.Contains(upper, q) {
			return q
		}
	}
	return ""
}
