package core

import (
	"errors"
	"testing"
)

func TestGobError_Error(t *testing.T) {
	err := NewError(ErrConfig, "missing field")
	if err.Error() == "" {
		t.Error("should have message")
	}
}

func TestGobError_Unwrap(t *testing.T) {
	inner := errors.New("inner error")
	wrapped := WrapError(ErrDatabase, "wrapper", inner)
	if !errors.Is(wrapped, inner) {
		t.Error("should unwrap to inner error")
	}
}

func TestGobError_Code(t *testing.T) {
	err := NewError(ErrLLM, "llm failed")
	var ge *GobError
	if errors.As(err, &ge) {
		if !errors.Is(ge.Category, ErrLLM) {
			t.Errorf("category = %v, want ErrLLM", ge.Category)
		}
	} else {
		t.Error("should be GobError")
	}
}

func TestSentinelErrors_Exist(t *testing.T) {
	errs := []error{
		ErrConfig, ErrDatabase, ErrLLM, ErrNetwork,
		ErrRateLimited, ErrUnauthorized, ErrCreditExhausted,
		ErrInjectionBlocked,
	}
	for _, e := range errs {
		if e == nil {
			t.Error("sentinel error should not be nil")
		}
		if e.Error() == "" {
			t.Error("sentinel error should have message")
		}
	}
}

func TestHTTPStatusForError_PreservesNestedActionableCategory(t *testing.T) {
	err := WrapError(ErrLLM, "all providers failed", NewError(ErrCreditExhausted, "provider quota exhausted"))
	if got := HTTPStatusForError(err); got != 402 {
		t.Fatalf("HTTPStatusForError(nested credit exhausted) = %d, want 402", got)
	}
}

func TestHTTPStatusForError_ProviderBreakerIsUnavailable(t *testing.T) {
	err := WrapError(ErrLLM, "all providers failed", NewError(ErrLLM, "provider ollama circuit breaker open"))
	if got := HTTPStatusForError(err); got != 503 {
		t.Fatalf("HTTPStatusForError(provider breaker) = %d, want 503", got)
	}
}

func TestHTTPStatusForError_InvalidProviderRequestIsBadGateway(t *testing.T) {
	err := WrapError(ErrLLM, "all providers failed", NewError(ErrLLM, `provider deepseek returned 400: {"error":{"type":"invalid_request_error"}}`))
	if got := HTTPStatusForError(err); got != 502 {
		t.Fatalf("HTTPStatusForError(invalid provider request) = %d, want 502", got)
	}
}

// TestOrDone_ContextCancelled was removed: its body was two comments describing what OrDone should
// do, and no code. The behaviour it described is worth testing -- see the orDone coverage in
// internal/core -- but a comment inside a Test function is documentation that reports as coverage.
