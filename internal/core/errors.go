package core

import (
	"errors"
	"fmt"
	"strings"
)

// Sentinel errors for common failure modes.
var (
	ErrConfig           = errors.New("configuration error")
	ErrChannel          = errors.New("channel error")
	ErrDatabase         = errors.New("database error")
	ErrLLM              = errors.New("llm error")
	ErrNetwork          = errors.New("network error")
	ErrPolicy           = errors.New("policy violation")
	ErrTool             = errors.New("tool execution error")
	ErrWallet           = errors.New("wallet error")
	ErrInjection        = errors.New("injection detected")
	ErrSchedule         = errors.New("schedule error")
	ErrA2A              = errors.New("a2a protocol error")
	ErrIO               = errors.New("io error")
	ErrSkill            = errors.New("skill error")
	ErrKeystore         = errors.New("keystore error")
	ErrInjectionBlocked = errors.New("injection blocked")
	ErrDuplicate        = errors.New("duplicate request")
	ErrNotFound         = errors.New("not found")
	ErrUnauthorized     = errors.New("unauthorized")
	ErrRateLimited      = errors.New("rate limited")
	ErrCreditExhausted  = errors.New("credit exhausted")
	ErrContextCapacity  = errors.New("context capacity exceeded")
	ErrGuardExhausted   = errors.New("guard retries exhausted")
	// ErrTurnBudgetExhausted marks a run stopped by the framework's ReAct turn ceiling. It is a
	// FRAMEWORK budget exhaustion, not a provider failure: reporting it as ErrLLM told operators
	// (and RCA) that inference broke when in fact the run simply ran out of allotted turns.
	ErrTurnBudgetExhausted = errors.New("turn budget exhausted")
)

// GobError wraps an error with a category and optional context.
type GobError struct {
	Category error
	Message  string
	Cause    error
}

func (e *GobError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Category, e.Message, e.Cause)
	}
	return fmt.Sprintf("%s: %s", e.Category, e.Message)
}

func (e *GobError) Unwrap() error {
	return e.Cause
}

func (e *GobError) Is(target error) bool {
	return errors.Is(e.Category, target)
}

// NewError creates a new GobError with the given category and message.
func NewError(category error, msg string) *GobError {
	return &GobError{Category: category, Message: msg}
}

// WrapError creates a new GobError wrapping an existing error.
func WrapError(category error, msg string, cause error) *GobError {
	return &GobError{Category: category, Message: msg, Cause: cause}
}

// HTTPStatusForError maps a pipeline/core error to the appropriate HTTP status code.
// This is the canonical error-to-status mapping (Rule 4.1: owned by core, not connectors).
// Connectors should call this instead of implementing their own status logic.
func HTTPStatusForError(err error) int {
	if err == nil {
		return 200
	}
	// Wrapped pipeline errors often carry the actionable category in the cause
	// chain, e.g. ErrLLM -> all providers failed -> ErrCreditExhausted. Preserve
	// those categories before falling back to the outer subsystem error.
	switch {
	case errors.Is(err, ErrCreditExhausted):
		return 402 // Payment Required
	case errors.Is(err, ErrRateLimited):
		return 429
	case errors.Is(err, ErrUnauthorized):
		return 403 // Forbidden
	case errors.Is(err, ErrNetwork):
		return 503
	case errors.Is(err, ErrNotFound):
		// A missing resource is the CALLER's mistake, not a server fault, however deeply the
		// not-found sits in the chain. Only a bare *GobError reached the 404 case below, so a
		// wrapped one -- fmt.Errorf("%w: session not found", ErrNotFound), or a not-found rewrapped
		// by an outer subsystem error -- fell through to 500. That is worse than a wrong number:
		// writeError MASKS 5xx as "internal error", so the caller got a bare 500 with the reason
		// stripped and had to read the daemon log to learn their session id did not exist.
		// (Recorded live: POST /api/sessions/{id}/messages, 2026-07-16.)
		return 404
	}
	lowerErr := strings.ToLower(err.Error())
	if errors.Is(err, ErrLLM) && containsAny(lowerErr,
		"invalid_request",
		"invalid request",
		"returned 400",
		"returned 422") {
		return 502 // Bad Gateway: provider rejected Roboticus' request contract.
	}
	if errors.Is(err, ErrLLM) && containsAny(lowerErr,
		"circuit breaker open",
		"circuit breaker force-opened",
		"no providers available",
		"all providers failed: llm error: provider",
		"all providers failed: network error") {
		return 503
	}
	var ge *GobError
	if errors.As(err, &ge) {
		switch {
		case errors.Is(ge.Category, ErrDuplicate):
			return 429 // Too Many Requests
		case errors.Is(ge.Category, ErrInjectionBlocked):
			return 403 // Forbidden
		case errors.Is(ge.Category, ErrUnauthorized):
			return 403 // Forbidden
		case errors.Is(ge.Category, ErrNotFound):
			return 404
		case errors.Is(ge.Category, ErrConfig):
			if containsAny(ge.Message, "empty message", "exceeds") {
				return 400 // Bad Request
			}
			return 500
		case errors.Is(ge.Category, ErrRateLimited):
			return 429
		case errors.Is(ge.Category, ErrCreditExhausted):
			return 402 // Payment Required
		case errors.Is(ge.Category, ErrNetwork):
			return 503
		}
	}
	return 500
}

func containsAny(s string, substrs ...string) bool {
	for _, sub := range substrs {
		if len(s) >= len(sub) {
			for i := 0; i <= len(s)-len(sub); i++ {
				if s[i:i+len(sub)] == sub {
					return true
				}
			}
		}
	}
	return false
}
