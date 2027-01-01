package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"roboticus/internal/hfcatalog"
)

// huggingBayBaseURL is the Hugging Bay origin. A var (not const) so tests can point
// the source at a mock server; production always uses the public host.
var huggingBayBaseURL = "https://huggingbay.xyz"

// hbPackSlug is the hosted-files pack that carries practical local-model files
// (GGUF, safetensors, onnx, ...). We fetch it and keep only the GGUFs.
const hbPackSlug = "hosted-local-model-files"

// huggingBay is the Source backed by Hugging Bay (huggingbay.xyz), an open registry
// that mirrors HuggingFace artifacts and hosts the file bytes itself with a
// published per-file SHA-256. Unlike HuggingFace (repo/revision/file -> derived
// resolve URL), each hosted file carries a self-contained download URL, so a
// resolved GGUF sets URL (and no revision); the provisioner fetches that URL and
// fail-closed verifies against the pinned SHA-256, the same trust boundary as HF.
type huggingBay struct {
	base   string
	client *http.Client
}

func newHuggingBay(client *http.Client) *huggingBay {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	return &huggingBay{base: huggingBayBaseURL, client: client}
}

func (h *huggingBay) Name() string { return HuggingBaySourceName }

// hbRow is the subset of a Hugging Bay downloadable-files row we consume. The API
// is file-centric: one row per hosted file across all artifacts in the pack.
type hbRow struct {
	Repo        string `json:"repo"`        // the mirrored HuggingFace repo id
	FilePath    string `json:"filePath"`    // file name within the artifact (may contain a subdir)
	Format      string `json:"format"`      // "gguf", "json", "safetensors", ...
	SizeBytes   int64  `json:"sizeBytes"`   // real hosted byte size
	SHA256      string `json:"sha256"`      // published content hash (the install-time pin)
	License     string `json:"license"`     // SPDX id
	DownloadURL string `json:"downloadUrl"` // resumable download path (root-relative, URL-encoded)
}

// Search returns Hugging Bay-hosted GGUF repos whose id matches query (substring,
// case-insensitive), permissive-license only, sorted by repo id, limited to limit.
func (h *huggingBay) Search(ctx context.Context, query string, limit int) ([]Model, error) {
	rows, err := h.fetchGGUFRows(ctx)
	if err != nil {
		return nil, err
	}
	limit = clampCatalogLimit(limit)
	q := strings.ToLower(strings.TrimSpace(query))
	seen := make(map[string]bool)
	out := make([]Model, 0)
	for _, r := range rows {
		if seen[r.Repo] {
			continue
		}
		license := hfcatalog.NormalizeLicense(r.License)
		// Clean-license guarantee, mirroring HuggingFace search: only surface
		// permissive-license GGUFs so the user can't install what discovery hides.
		if !hfcatalog.IsPermissiveLicense(license) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(r.Repo), q) {
			continue
		}
		seen[r.Repo] = true
		out = append(out, Model{Repo: r.Repo, License: license})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Repo < out[j].Repo })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ListGGUFs returns every hosted GGUF in a repo (with a published SHA-256), smallest
// first. Non-GGUF and hash-less files are omitted upstream in fetchGGUFRows.
func (h *huggingBay) ListGGUFs(ctx context.Context, repo string) ([]GGUF, error) {
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	if repo == "" {
		return nil, fmt.Errorf("repo is required")
	}
	rows, err := h.fetchGGUFRows(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]GGUF, 0)
	for _, r := range rows {
		if !strings.EqualFold(r.Repo, repo) {
			continue
		}
		out = append(out, h.ggufFromRow(r))
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no hosted GGUF files for repo %q on Hugging Bay", repo)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Size < out[j].Size })
	return out, nil
}

// Resolve picks the best hosted GGUF in a repo (preferring Q4_K_M, the bundled
// standard) and resolves it to a SHA-pinned spec.
func (h *huggingBay) Resolve(ctx context.Context, repo string) (GGUF, error) {
	files, err := h.ListGGUFs(ctx, repo)
	if err != nil {
		return GGUF{}, err
	}
	return pickPreferredGGUF(files), nil
}

// ResolveFile resolves a specific hosted GGUF file (quant) in a repo.
func (h *huggingBay) ResolveFile(ctx context.Context, repo, file string) (GGUF, error) {
	file = strings.TrimSpace(file)
	if file == "" {
		return GGUF{}, fmt.Errorf("file is required")
	}
	files, err := h.ListGGUFs(ctx, repo)
	if err != nil {
		return GGUF{}, err
	}
	for _, g := range files {
		if g.File == file {
			return g, nil
		}
	}
	return GGUF{}, fmt.Errorf("no hosted GGUF file %q in Hugging Bay repo %q", file, repo)
}

// fetchGGUFRows fetches the hosted-files pack and returns only the GGUF rows that
// carry a content hash and are not multimodal projectors (which the chat host
// cannot load). One fetch backs search, list, and resolve; the pack is small.
func (h *huggingBay) fetchGGUFRows(ctx context.Context) ([]hbRow, error) {
	endpoint := h.base + "/api/downloadable-files?pack=" + hbPackSlug + "&limit=100"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("hugging bay catalog: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("hugging bay catalog returned status %d", resp.StatusCode)
	}

	var body struct {
		Rows []hbRow `json:"rows"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("decode hugging bay response: %w", err)
	}
	out := make([]hbRow, 0, len(body.Rows))
	for _, r := range body.Rows {
		if !strings.EqualFold(strings.TrimSpace(r.Format), "gguf") {
			continue
		}
		if strings.TrimSpace(r.SHA256) == "" {
			continue // no content hash -> not fail-closed verifiable, so not installable
		}
		if hfcatalog.IsProjectorGGUF(r.FilePath) {
			continue // CLIP/vision projector companion, not a standalone chat model
		}
		out = append(out, r)
	}
	return out, nil
}

// ggufFromRow maps a hosted-file row to a resolved GGUF. URL is the absolute
// download URL (the row's path is root-relative and already correctly URL-encoded);
// Revision stays empty because Hugging Bay hosts by URL, not by HF commit SHA.
func (h *huggingBay) ggufFromRow(r hbRow) GGUF {
	url := strings.TrimSpace(r.DownloadURL)
	if !strings.HasPrefix(strings.ToLower(url), "http") {
		url = h.base + url
	}
	return GGUF{
		Repo:   r.Repo,
		File:   r.FilePath,
		SHA256: strings.ToLower(strings.TrimSpace(r.SHA256)),
		Size:   r.SizeBytes,
		Quant:  hfcatalog.ExtractQuant(r.FilePath),
		URL:    url,
	}
}

// pickPreferredGGUF chooses the bundled-standard quant (Q4_K_M), then any Q4, else
// the first (smallest, since callers pass a size-sorted slice). Mirrors the
// HuggingFace resolve preference so both sources default to the same quant tier.
func pickPreferredGGUF(files []GGUF) GGUF {
	for _, pref := range []string{"q4_k_m", "q4_k", "q4"} {
		for _, g := range files {
			if strings.Contains(strings.ToLower(g.File), pref) {
				return g
			}
		}
	}
	return files[0]
}

// clampCatalogLimit bounds a search limit to [1,50], defaulting to 24 — identical to
// the HuggingFace search clamp so both sources cap result sets the same way.
func clampCatalogLimit(limit int) int {
	if limit <= 0 || limit > 50 {
		return 24
	}
	return limit
}
