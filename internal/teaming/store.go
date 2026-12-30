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

	"kopos/internal/db"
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
	pattern := "%" + q + "%"
	var (
		sqlStmt string
		args    []any
	)
	if cat := strings.TrimSpace(req.Category); cat != "" {
		sqlStmt = `SELECT id, category, key, value, confidence, provenance, updated_at
			FROM semantic_memory
			WHERE memory_state = 'active' AND category = ?
			  AND (key LIKE ? OR value LIKE ?)
			ORDER BY confidence DESC, updated_at DESC LIMIT ?`
		args = []any{cat, pattern, pattern, limit}
	} else {
		sqlStmt = `SELECT id, category, key, value, confidence, provenance, updated_at
			FROM semantic_memory
			WHERE memory_state = 'active'
			  AND (key LIKE ? OR value LIKE ? OR category LIKE ?)
			ORDER BY confidence DESC, updated_at DESC LIMIT ?`
		args = []any{pattern, pattern, pattern, limit}
	}
	rows, err := store.QueryContext(ctx, sqlStmt, args...)
	if err != nil {
		return nil, fmt.Errorf("memory query failed: %w", err)
	}
	defer func() { _ = rows.Close() }()
	items := make([]MemoryItem, 0)
	for rows.Next() {
		var it MemoryItem
		if scanErr := rows.Scan(&it.ID, &it.Category, &it.Key, &it.Content, &it.Confidence, &it.Source, &it.UpdatedAt); scanErr == nil {
			items = append(items, it)
		}
	}
	return items, rows.Err()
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
	_, err := store.ExecContext(ctx, `
		INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state, state_reason, provenance, updated_at)
		VALUES (?, ?, ?, ?, ?, 'active', ?, ?, datetime('now'))
		ON CONFLICT(category, key) DO UPDATE SET
			value = excluded.value,
			confidence = excluded.confidence,
			memory_state = 'active',
			state_reason = excluded.state_reason,
			provenance = excluded.provenance,
			updated_at = datetime('now')`,
		id, category, key, content, conf, "shared by peer "+peerName, source)
	if err != nil {
		return MemoryShareResponse{}, fmt.Errorf("store shared memory: %w", err)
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
	peerDir := SanitizePeerDirName(peerName)
	root := filepath.Join(ws, "peer-artifacts", peerDir)
	dest := filepath.Join(root, filepath.FromSlash(cleanRel))
	if !strings.HasPrefix(filepath.Clean(dest), filepath.Clean(root)+string(filepath.Separator)) {
		return ArtifactTransferResponse{}, ErrInvalidPath
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return ArtifactTransferResponse{}, fmt.Errorf("create artifact dir: %w", err)
	}
	tmp := dest + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return ArtifactTransferResponse{}, fmt.Errorf("write artifact: %w", err)
	}
	if err := os.Rename(tmp, dest); err != nil {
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
