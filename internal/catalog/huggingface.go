package catalog

import (
	"context"
	"net/http"

	"roboticus/internal/hfcatalog"
)

// huggingFace is the Source backed by the public HuggingFace model index. It is a
// thin adapter over internal/hfcatalog (the pre-existing HF discovery path) so the
// HF behavior — permissive-license filtering, LFS SHA pinning, Q4_K_M preference —
// stays defined in one place and both the CLI and dashboard reach it through the
// same Source seam as any alternative source.
type huggingFace struct{ client *http.Client }

func newHuggingFace(client *http.Client) *huggingFace { return &huggingFace{client: client} }

func (h *huggingFace) Name() string { return DefaultSourceName }

func (h *huggingFace) Search(ctx context.Context, query string, limit int) ([]Model, error) {
	hits, err := hfcatalog.Search(ctx, h.client, query, limit)
	if err != nil {
		return nil, err
	}
	out := make([]Model, 0, len(hits))
	for _, m := range hits {
		out = append(out, Model{Repo: m.Repo, License: m.License, Downloads: m.Downloads, Likes: m.Likes})
	}
	return out, nil
}

func (h *huggingFace) Resolve(ctx context.Context, repo string) (GGUF, error) {
	r, err := hfcatalog.Resolve(ctx, h.client, repo)
	if err != nil {
		return GGUF{}, err
	}
	return ggufFromHF(r), nil
}

func (h *huggingFace) ResolveFile(ctx context.Context, repo, file string) (GGUF, error) {
	r, err := hfcatalog.ResolveFile(ctx, h.client, repo, file)
	if err != nil {
		return GGUF{}, err
	}
	return ggufFromHF(r), nil
}

func (h *huggingFace) ListGGUFs(ctx context.Context, repo string) ([]GGUF, error) {
	files, err := hfcatalog.ListGGUFs(ctx, h.client, repo)
	if err != nil {
		return nil, err
	}
	out := make([]GGUF, 0, len(files))
	for _, f := range files {
		out = append(out, ggufFromHF(f))
	}
	return out, nil
}

// ggufFromHF maps an hfcatalog.ResolvedGGUF to the source-neutral GGUF. URL is left
// empty: the provisioner derives the HuggingFace resolve URL from Repo/Revision/File.
func ggufFromHF(r hfcatalog.ResolvedGGUF) GGUF {
	return GGUF{
		Repo:     r.Repo,
		Revision: r.Revision,
		File:     r.File,
		SHA256:   r.SHA256,
		Size:     r.Size,
		Quant:    r.Quant,
	}
}
