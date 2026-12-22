package core

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
)

// IsPathAllowed checks if a path is within the allowed workspace boundaries.
func IsPathAllowed(path string, workspace string, allowedPaths []string) bool {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}

	// Block path traversal attempts.
	if strings.Contains(path, "..") {
		return false
	}

	// Check workspace containment.
	absWorkspace, err := filepath.Abs(workspace)
	if err != nil {
		return false
	}
	if absPath == absWorkspace || strings.HasPrefix(absPath, absWorkspace+string(filepath.Separator)) {
		return true
	}

	// Check additional allowed paths.
	for _, allowed := range allowedPaths {
		absAllowed, err := filepath.Abs(allowed)
		if err != nil {
			continue
		}
		if absPath == absAllowed || strings.HasPrefix(absPath, absAllowed+string(filepath.Separator)) {
			return true
		}
	}

	return false
}

// HashSHA256 returns the hex-encoded SHA-256 hash of data.
func HashSHA256(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}
