// Package catalog provides a selectable, read-only model-discovery source behind a
// single Source interface, so the CLI (`models catalog ... --source`) and the
// dashboard Catalog controls can browse and resolve installable GGUF chat models
// from HuggingFace OR an alternative registry (Hugging Bay) through one code path.
//
// A source performs only unauthenticated GET requests (search, list a repo's GGUF
// files, resolve one to a SHA-pinned spec). It does NOT download: install is handled
// by the existing GGUF provisioning path (internal/llm.ProvisionGGUF), which
// fail-closed verifies the bytes against the resolved SHA256 regardless of origin.
// That content hash is the trust boundary: an alternative source's hosted bytes are
// untrusted; the pin is the control (identical guarantee to the HuggingFace path).
package catalog

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

// Model is a discovered model repository from a catalog source: enough to show in a
// search result and to feed back into ListGGUFs/Resolve. Downloads/Likes are 0 for
// sources that do not report popularity signals.
type Model struct {
	Repo      string
	License   string
	Downloads int
	Likes     int
}

// GGUF is a fully-resolved, SHA-pinned installable GGUF file, ready to hand to the
// provisioning path. URL is set for sources whose files are addressed by a
// self-contained download URL (Hugging Bay); it is empty for HuggingFace, whose
// download URL the provisioner derives from Repo/Revision/File. Exactly one of
// Revision or URL locates the bytes.
type GGUF struct {
	Repo     string
	Revision string
	File     string
	SHA256   string
	Size     int64
	Quant    string
	URL      string
}

// Source is a selectable model catalog. All methods are read-only network calls;
// download/verify/pin is handled downstream from a resolved GGUF, not here.
type Source interface {
	// Name is the canonical source id (e.g. "huggingface", "huggingbay").
	Name() string
	// Search returns models matching query, most-relevant first, limited to limit.
	Search(ctx context.Context, query string, limit int) ([]Model, error)
	// Resolve picks the best GGUF in a repo (preferring the bundled-standard quant)
	// and resolves it to a SHA-pinned spec.
	Resolve(ctx context.Context, repo string) (GGUF, error)
	// ResolveFile resolves a specific GGUF file (quant) in a repo.
	ResolveFile(ctx context.Context, repo, file string) (GGUF, error)
	// ListGGUFs returns every installable (SHA-verifiable) GGUF in a repo, smallest
	// first.
	ListGGUFs(ctx context.Context, repo string) ([]GGUF, error)
}

// Canonical catalog source names.
const (
	// DefaultSourceName is the source used when the caller specifies none.
	DefaultSourceName = "huggingface"
	// HuggingBaySourceName is the canonical id for the Hugging Bay catalog source.
	HuggingBaySourceName = "huggingbay"
)

// SourceNames lists the selectable source ids, in display order (default first).
func SourceNames() []string { return []string{DefaultSourceName, HuggingBaySourceName} }

// ByName returns the catalog Source for a source id (aliases accepted: "hf",
// "bay"/"hb"). An empty name resolves to the default (HuggingFace). client may be
// nil (each source applies its own default timeout).
func ByName(name string, client *http.Client) (Source, error) {
	switch canonicalSourceName(name) {
	case DefaultSourceName:
		return newHuggingFace(client), nil
	case HuggingBaySourceName:
		return newHuggingBay(client), nil
	default:
		return nil, fmt.Errorf("unknown catalog source %q (valid: %s)", strings.TrimSpace(name), strings.Join(SourceNames(), ", "))
	}
}

// canonicalSourceName folds source aliases to a canonical id, returning the raw
// (lowercased) input for anything unrecognized so ByName can report it.
func canonicalSourceName(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", DefaultSourceName, "hf":
		return DefaultSourceName
	case HuggingBaySourceName, "hugging-bay", "hb", "bay":
		return HuggingBaySourceName
	default:
		return strings.ToLower(strings.TrimSpace(name))
	}
}
