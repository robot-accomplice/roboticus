package core

import (
	"errors"
	"fmt"
	"testing"
)

func TestGobErrorIs(t *testing.T) {
	err := NewError(ErrDatabase, "connection failed")
	if !errors.Is(err, ErrDatabase) {
		t.Error("GobError should match ErrDatabase")
	}
	if errors.Is(err, ErrConfig) {
		t.Error("GobError should not match ErrConfig")
	}
}

func TestGobErrorWraps(t *testing.T) {
	cause := fmt.Errorf("socket timeout")
	err := WrapError(ErrNetwork, "request failed", cause)

	if !errors.Is(err, ErrNetwork) {
		t.Error("wrapped error should match ErrNetwork category")
	}

	unwrapped := errors.Unwrap(err)
	if unwrapped == nil {
		t.Error("Unwrap should return the cause")
	}

	expected := "network error: request failed: socket timeout"
	if err.Error() != expected {
		t.Errorf("got %q, want %q", err.Error(), expected)
	}
}

func TestGobErrorNoWrap(t *testing.T) {
	err := NewError(ErrConfig, "bad port")
	expected := "configuration error: bad port"
	if err.Error() != expected {
		t.Errorf("got %q, want %q", err.Error(), expected)
	}
}

// TestHTTPStatusForError_NotFoundSurvivesWrapping pins that a missing resource stays a 404 however
// deeply the not-found sits in the cause chain.
//
// Only a BARE *GobError reached the 404 case, so a wrapped not-found fell through to 500. That is
// worse than a wrong status code: writeError MASKS 5xx as "internal error", so the caller receives
// a bare 500 with the reason stripped. Recorded live on 2026-07-16: POST
// /api/sessions/{id}/messages with an id that did not exist returned 500 and the reason was only
// discoverable by reading the daemon's log on the host.
//
// A missing resource is the CALLER's mistake. The function's own contract says to preserve the
// actionable category from the cause chain rather than fall back to the outer subsystem error;
// ErrNotFound was simply missing from that list.
func TestHTTPStatusForError_NotFoundSurvivesWrapping(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{"bare categorized error", NewError(ErrNotFound, "session not found")},
		{"wrapped by an outer subsystem error", WrapError(ErrDatabase, "post message", NewError(ErrNotFound, "session not found"))},
		{"plain %w wrap", fmt.Errorf("%w: session not found", ErrNotFound)},
	}
	for _, tc := range tests {
		if got := HTTPStatusForError(tc.err); got != 404 {
			t.Errorf("%s: got %d, want 404 (a missing resource is the caller's mistake, not a server fault)", tc.name, got)
		}
	}
}
