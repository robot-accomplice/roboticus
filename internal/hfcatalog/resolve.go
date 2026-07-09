package hfcatalog

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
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
	revision, ggufs, err := fetchGGUFCandidates(ctx, client, repo)
	if err != nil {
		return ResolvedGGUF{}, err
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
	return resolvedFrom(repo, revision, pick)
}

// ResolveFile resolves a SPECIFIC GGUF file in a repo (any quant the repo
// publishes), so a user can install any catalog entry, not only the Q4_K_M default
// Resolve picks. The file must be one of the repo's GGUF files and LFS-backed.
func ResolveFile(ctx context.Context, client *http.Client, repo, file string) (ResolvedGGUF, error) {
	file = strings.TrimSpace(file)
	if file == "" {
		return ResolvedGGUF{}, fmt.Errorf("file is required")
	}
	revision, ggufs, err := fetchGGUFCandidates(ctx, client, repo)
	if err != nil {
		return ResolvedGGUF{}, err
	}
	for _, g := range ggufs {
		if g.path == file {
			return resolvedFrom(repo, revision, g)
		}
	}
	return ResolvedGGUF{}, fmt.Errorf("repo %q has no GGUF file %q", repo, file)
}

// ListGGUFs returns every LFS-backed GGUF file in a repo, sorted smallest-first, so
// the UI can show all installable entries with their REAL on-disk size (the basis
// for an accurate hardware-fit check) instead of guessing from the model name.
// Non-LFS files are omitted: with no content hash they cannot be tamper-verified on
// download.
func ListGGUFs(ctx context.Context, client *http.Client, repo string) ([]ResolvedGGUF, error) {
	revision, ggufs, err := fetchGGUFCandidates(ctx, client, repo)
	if err != nil {
		return nil, err
	}
	out := make([]ResolvedGGUF, 0, len(ggufs))
	for _, g := range ggufs {
		if g.oid == "" {
			continue
		}
		r, _ := resolvedFrom(repo, revision, g)
		out = append(out, r)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("repo %q has no verifiable (LFS-backed) GGUF files", repo)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Size < out[j].Size })
	return out, nil
}

type ggufCandidate struct {
	path string
	size int64
	oid  string
}

func resolvedFrom(repo, revision string, c ggufCandidate) (ResolvedGGUF, error) {
	if c.oid == "" {
		return ResolvedGGUF{}, fmt.Errorf("GGUF %q in %q is not LFS-backed (no content hash to verify)", c.path, repo)
	}
	return ResolvedGGUF{
		Repo:     repo,
		Revision: revision,
		File:     c.path,
		SHA256:   c.oid,
		Size:     c.size,
		Quant:    ExtractQuant(c.path),
	}, nil
}

// fetchGGUFCandidates resolves a repo to its immutable commit revision and the GGUF
// files it contains (LFS content hash + size where available). Shared by Resolve,
// ResolveFile, and ListGGUFs so the HF info+tree fetch lives in one place.
func fetchGGUFCandidates(ctx context.Context, client *http.Client, repo string) (string, []ggufCandidate, error) {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	if repo == "" {
		return "", nil, fmt.Errorf("repo is required")
	}

	var info struct {
		SHA string `json:"sha"`
	}
	if err := getJSON(ctx, client, "https://huggingface.co/api/models/"+repo, &info); err != nil {
		return "", nil, fmt.Errorf("huggingface model info: %w", err)
	}
	if info.SHA == "" {
		return "", nil, fmt.Errorf("huggingface repo %q has no resolvable commit", repo)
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
		return "", nil, fmt.Errorf("huggingface file tree: %w", err)
	}

	var ggufs []ggufCandidate
	for _, f := range tree {
		if f.Type == "directory" || !strings.HasSuffix(strings.ToLower(f.Path), ".gguf") {
			continue
		}
		if IsProjectorGGUF(f.Path) {
			continue // CLIP/vision projector — a companion file, not a chat model
		}
		oid, size := "", f.Size
		if f.LFS != nil {
			oid, size = f.LFS.OID, f.LFS.Size
		}
		ggufs = append(ggufs, ggufCandidate{path: f.Path, size: size, oid: oid})
	}
	if len(ggufs) == 0 {
		return "", nil, fmt.Errorf("repo %q contains no GGUF files", repo)
	}
	return info.SHA, ggufs, nil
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

// IsProjectorGGUF reports whether a GGUF is a multimodal projector (a CLIP vision
// adapter, named "*mmproj*.gguf") rather than a standalone chat model. Projectors
// are companions to a multimodal model and cannot serve chat on their own — the
// bundled llama.cpp host fails to load one ("unsupported model architecture:
// 'clip'") — so they must never be offered as installable chat models (a pinned
// projector becomes a junk, unloadable entry in the routing chain).
func IsProjectorGGUF(path string) bool {
	return strings.Contains(strings.ToLower(path), "mmproj")
}

// ExtractQuant pulls a human quant label (e.g. Q4_K_M) out of a GGUF filename.
func ExtractQuant(file string) string {
	upper := strings.ToUpper(file)
	for _, q := range []string{"Q4_K_M", "Q4_K_S", "Q5_K_M", "Q5_K_S", "Q8_0", "Q6_K", "Q4_0", "Q3_K_M", "F16"} {
		if strings.Contains(upper, q) {
			return q
		}
	}
	return ""
}
