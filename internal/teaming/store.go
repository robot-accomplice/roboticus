package teaming

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"roboticus/internal/db"
)

var (
	ErrInvalidPath     = errors.New("rel_path must be a clean relative path without traversal")
	ErrInvalidBase64   = errors.New("invalid content_base64")
	ErrArtifactTooBig  = errors.New("artifact exceeds maximum size")
	ErrChecksumMismatch = errors.New("sha256 checksum mismatch")
	ErrNoWorkspace     = errors.New("workspace not configured")
)

// QueryPeerMemory searches active semantic_memory rows matching req.Query (and optional req.Category).
func QueryPeerMemory(ctx context.Context, store *db.Store, req MemoryQueryRequest) ([]MemoryItem, error) {
	if store == nil {
		return nil, errors.New("store not configured")
	}
	q := strings.TrimSpace(req.Query)
	if q == "" {
		return nil, errors.New("query is required")
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	rows, err := store.QueryPeerSemanticMemory(ctx, q, strings.TrimSpace(req.Category), limit)
	if err != nil {
		return nil, err
	}
	items := make([]MemoryItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, MemoryItem{
			ID:         r.ID,
			Category:   r.Category,
			Key:        r.Key,
			Content:    r.Content,
			Confidence: r.Confidence,
			Source:     r.Source,
			UpdatedAt:  r.UpdatedAt,
		})
	}
	return items, nil
}

// StorePeerMemory upserts a peer-shared fact/knowledge item into semantic_memory with peer provenance.
func StorePeerMemory(ctx context.Context, store *db.Store, peerName string, req MemoryShareRequest) (MemoryShareResponse, error) {
	if store == nil {
		return MemoryShareResponse{}, errors.New("store not configured")
	}
	key := strings.TrimSpace(req.Key)
	content := strings.TrimSpace(req.Content)
	if key == "" || content == "" {
		return MemoryShareResponse{}, errors.New("key and content are required")
	}
	category := strings.TrimSpace(req.Category)
	if category == "" {
		category = "peer_shared"
	}
	conf := req.Confidence
	if conf <= 0 || conf > 1 {
		conf = 0.85
	}
	var b [12]byte
	_, _ = rand.Read(b[:])
	id := "pmem_" + hex.EncodeToString(b[:])
	source := "peer:" + peerName
	if err := store.UpsertPeerSemanticMemory(ctx, id, category, key, content, conf, "shared by peer "+peerName, source); err != nil {
		return MemoryShareResponse{}, err
	}
	return MemoryShareResponse{ID: id, Category: category, Key: key, Source: source}, nil
}

// SavePeerArtifact validates, confines, and atomically persists an artifact under
// <workspace>/peer-artifacts/<peerName>/<relPath>.
func SavePeerArtifact(workspace, peerName string, req ArtifactTransferRequest, maxBytes int) (ArtifactTransferResponse, error) {
	cleanRel, valid := SanitizeArtifactRelPath(req.RelPath)
	if !valid {
		return ArtifactTransferResponse{}, ErrInvalidPath
	}
	raw, err := base64.StdEncoding.DecodeString(req.ContentBase64)
	if err != nil {
		return ArtifactTransferResponse{}, ErrInvalidBase64
	}
	if maxBytes <= 0 {
		maxBytes = 10 << 20
	}
	if len(raw) > maxBytes {
		return ArtifactTransferResponse{}, fmt.Errorf("%w (%d > %d)", ErrArtifactTooBig, len(raw), maxBytes)
	}
	digest := db.ComputeMessageDigest(raw)
	if want := strings.ToLower(strings.TrimSpace(req.SHA256)); want != "" && want != digest {
		return ArtifactTransferResponse{}, ErrChecksumMismatch
	}
	ws := strings.TrimSpace(workspace)
	if ws == "" {
		return ArtifactTransferResponse{}, ErrNoWorkspace
	}
	absBase, err := filepath.Abs(filepath.Join(ws, "peer-artifacts"))
	if err != nil {
		return ArtifactTransferResponse{}, ErrInvalidPath
	}
	peerDir := SanitizePeerDirName(peerName)
	if peerDir == "" || peerDir == "." || peerDir == ".." || strings.Contains(peerDir, "..") || strings.ContainsAny(peerDir, `/\`) {
		return ArtifactTransferResponse{}, ErrInvalidPath
	}
	absRoot, err := filepath.Abs(filepath.Join(absBase, peerDir))
	if err != nil || !strings.HasPrefix(absRoot, absBase+string(filepath.Separator)) {
		return ArtifactTransferResponse{}, ErrInvalidPath
	}
	absDest, err := filepath.Abs(filepath.Join(absRoot, filepath.FromSlash(cleanRel)))
	if err != nil || !strings.HasPrefix(absDest, absRoot+string(filepath.Separator)) {
		return ArtifactTransferResponse{}, ErrInvalidPath
	}
	destDir := filepath.Dir(absDest)
	if destDir != absRoot && !strings.HasPrefix(destDir, absRoot+string(filepath.Separator)) {
		return ArtifactTransferResponse{}, ErrInvalidPath
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return ArtifactTransferResponse{}, fmt.Errorf("create artifact dir: %w", err)
	}
	tmp := absDest + ".tmp"
	if !strings.HasPrefix(tmp, absRoot+string(filepath.Separator)) {
		return ArtifactTransferResponse{}, ErrInvalidPath
	}
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return ArtifactTransferResponse{}, fmt.Errorf("write artifact: %w", err)
	}
	if err := os.Rename(tmp, absDest); err != nil {
		_ = os.Remove(tmp)
		return ArtifactTransferResponse{}, fmt.Errorf("finalize artifact: %w", err)
	}
	savedRel := filepath.ToSlash(filepath.Join("peer-artifacts", peerDir, cleanRel))
	return ArtifactTransferResponse{
		SavedPath: savedRel,
		Bytes:     len(raw),
		SHA256:    digest,
	}, nil
}
