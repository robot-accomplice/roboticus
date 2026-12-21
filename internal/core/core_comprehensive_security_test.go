// Code organization: test file split by responsibility (~500-line cap).

package core

import (
	"context"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// security.go — additional edge cases
// ---------------------------------------------------------------------------

func TestIsPathAllowed_WorkspaceExact(t *testing.T) {
	// Path equals workspace.
	if !IsPathAllowed("/workspace", "/workspace", nil) {
		t.Error("path equal to workspace should be allowed")
	}
}

func TestIsPathAllowed_AllowedExact(t *testing.T) {
	// Path equals an allowed path exactly.
	if !IsPathAllowed("/opt/data", "/workspace", []string{"/opt/data"}) {
		t.Error("path equal to allowed path should be allowed")
	}
}

func TestHashSHA256_EmptyInput(t *testing.T) {
	hash := HashSHA256([]byte{})
	// SHA-256 of empty is well-known.
	expected := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	if hash != expected {
		t.Errorf("hash of empty = %q, want %q", hash, expected)
	}
}

// ---------------------------------------------------------------------------
// bgwork.go — NewBackgroundWorker edge case
// ---------------------------------------------------------------------------

func TestNewBackgroundWorker_ZeroConcurrency(t *testing.T) {
	w := NewBackgroundWorker(0)
	// Should default to 16 and not panic.
	var ran bool
	w.Submit("test", func(_ context.Context) {
		ran = true
	})
	w.Drain(time.Second)
	if !ran {
		t.Error("task should have run with default concurrency")
	}
}
