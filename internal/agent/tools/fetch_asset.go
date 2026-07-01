package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

// FetchAssetTool downloads a remote binary asset (image or other media) to the per-turn
// artifact directory via the SSRF-protected, size-capped MediaService (wired as the
// FetchAsset hook), so the agent can actually fulfill "download this image" instead of
// falsely denying the capability (the recorded false-capability-denial). It refuses an
// HTML page masquerading as an asset and honors an optional expected content-type prefix.
type FetchAssetTool struct{}

func (t *FetchAssetTool) Name() string { return "fetch_asset" }
func (t *FetchAssetTool) Description() string {
	return "Download a remote binary asset (image/media) from a URL to your workspace so you can use or deliver it. Params: url (required); max_bytes (optional size cap); expected_content_type (optional required prefix, e.g. \"image/\")."
}
func (t *FetchAssetTool) Risk() RiskLevel { return RiskCaution }
func (t *FetchAssetTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"url":{"type":"string","description":"The asset URL to download"},"max_bytes":{"type":"integer","description":"Optional maximum size in bytes"},"expected_content_type":{"type":"string","description":"Optional required content-type prefix, e.g. image/"}},"required":["url"]}`)
}

func (t *FetchAssetTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var p struct {
		URL                 string `json:"url"`
		MaxBytes            int64  `json:"max_bytes"`
		ExpectedContentType string `json:"expected_content_type"`
	}
	_ = json.Unmarshal([]byte(params), &p)
	url := strings.TrimSpace(p.URL)
	if url == "" {
		return &Result{Output: "No url provided. Pass the asset URL in `url`."}, nil
	}
	if tctx == nil || tctx.FetchAsset == nil {
		return &Result{Output: "Asset download is unavailable in this context."}, nil
	}
	fa, err := tctx.FetchAsset(ctx, url, p.MaxBytes)
	if err != nil {
		return &Result{Output: fmt.Sprintf("Could not download %s: %v", url, err)}, nil
	}
	// Guardrail: reject an HTML page masquerading as an asset (a common "download the
	// image" failure where the URL returns a gallery page, not the binary).
	if strings.HasPrefix(strings.ToLower(fa.ContentType), "text/html") {
		return &Result{Output: fmt.Sprintf("%s returned an HTML page (%s), not a downloadable asset. Provide a direct asset URL.", url, fa.ContentType)}, nil
	}
	if exp := strings.TrimSpace(p.ExpectedContentType); exp != "" && !strings.HasPrefix(strings.ToLower(fa.ContentType), strings.ToLower(exp)) {
		return &Result{Output: fmt.Sprintf("%s has content-type %s, not the expected %s.", url, fa.ContentType, exp)}, nil
	}

	dir := strings.TrimSpace(tctx.DestinationRoot)
	if dir == "" {
		dir = strings.TrimSpace(tctx.Workspace)
	}
	if dir == "" {
		return &Result{Output: "No destination directory is available to save the asset in this context."}, nil
	}
	filename := sanitizeAssetFilename(fa.Filename, url, fa.ContentType)
	resolved := filepath.Join(filepath.Clean(dir), filename)
	if err := tctx.GetFS().WriteFile(resolved, fa.Data, 0o644); err != nil {
		return nil, fmt.Errorf("saving asset: %w", err)
	}
	sum := sha256.Sum256(fa.Data)
	proof := ArtifactProof{
		ProofType:     "artifact_write",
		ArtifactKind:  "media",
		Path:          filename,
		ResolvedPath:  resolved,
		Bytes:         len(fa.Data),
		ContentSHA256: hex.EncodeToString(sum[:]),
	}
	return &Result{
		Output:   fmt.Sprintf("Downloaded %s (%s, %d bytes) to %s. sha256=%s", url, fa.ContentType, len(fa.Data), filename, proof.ContentSHA256),
		Metadata: proof.Metadata(),
		Source:   "builtin",
	}, nil
}

// sanitizeAssetFilename produces a safe basename for a downloaded asset: prefer the
// server-suggested filename, else the URL's last path segment, else a generic name with
// an extension inferred from the content-type. Always a basename (no path), so a hostile
// filename cannot traverse out of the artifact dir.
func sanitizeAssetFilename(suggested, rawURL, contentType string) string {
	name := strings.TrimSpace(suggested)
	if name == "" {
		trimmed := rawURL
		if i := strings.IndexAny(trimmed, "?#"); i >= 0 {
			trimmed = trimmed[:i]
		}
		name = path.Base(trimmed)
	}
	name = filepath.Base(name) // strip any path components (traversal-safe)
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = "asset" + extForContentType(strings.ToLower(contentType))
	}
	return name
}

func extForContentType(ct string) string {
	switch {
	case strings.HasPrefix(ct, "image/png"):
		return ".png"
	case strings.HasPrefix(ct, "image/jpeg"):
		return ".jpg"
	case strings.HasPrefix(ct, "image/gif"):
		return ".gif"
	case strings.HasPrefix(ct, "image/webp"):
		return ".webp"
	default:
		return ".bin"
	}
}
