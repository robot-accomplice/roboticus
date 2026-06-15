package api

import (
	"encoding/json"
	"errors"
	"net/http"
)

// ProblemDetails implements RFC 9457 Problem Details for HTTP APIs.
// All API error responses use this format with Content-Type: application/problem+json.
type ProblemDetails struct {
	Type     string `json:"type"`               // URI reference identifying the problem type
	Title    string `json:"title"`              // Short human-readable summary
	Status   int    `json:"status"`             // HTTP status code
	Detail   string `json:"detail,omitempty"`   // Occurrence-specific explanation
	Instance string `json:"instance,omitempty"` // URI identifying this occurrence
}

// Common problem type URIs.
const (
	ProblemTypeBlank        = "about:blank"
	ProblemTypeInjection    = "urn:roboticus:problem:injection-blocked"
	ProblemTypeRateLimited  = "urn:roboticus:problem:rate-limited"
	ProblemTypeUnauthorized = "urn:roboticus:problem:unauthorized"
)

// WriteProblem writes an RFC 9457 problem+json response.
func WriteProblem(w http.ResponseWriter, status int, detail string) {
	WriteProblemWithType(w, status, ProblemTypeBlank, detail)
}

// WriteProblemWithType writes an RFC 9457 response with a specific problem type URI.
func WriteProblemWithType(w http.ResponseWriter, status int, problemType, detail string) {
	pd := ProblemDetails{
		Type:   problemType,
		Title:  http.StatusText(status),
		Status: status,
		Detail: detail,
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(pd)
}

// ProblemError carries an RFC 9457 ProblemDetails through Go's error chain.
// A deeper layer can return a *ProblemError to say exactly what is wrong and
// at what HTTP status WITHOUT importing net/http semantics at the call site or
// hand-mapping the failure in every handler; the HTTP boundary unwraps it once
// (see WriteError) and renders the right status + body. Errors that aren't
// *ProblemError fall back to 500, so a missed wrap degrades safely.
type ProblemError struct {
	Problem ProblemDetails
}

// Error implements the error interface, preferring the occurrence-specific
// detail and falling back to the problem title.
func (e *ProblemError) Error() string {
	if e.Problem.Detail != "" {
		return e.Problem.Detail
	}
	return e.Problem.Title
}

// NewProblemError builds a *ProblemError for the given status, problem type, and
// detail. An empty problemType defaults to about:blank; an empty title is filled
// from the status code.
func NewProblemError(status int, problemType, detail string) *ProblemError {
	if problemType == "" {
		problemType = ProblemTypeBlank
	}
	return &ProblemError{Problem: ProblemDetails{
		Type:   problemType,
		Title:  StatusTitle(status),
		Status: status,
		Detail: detail,
	}}
}

// WriteError renders any error as RFC 9457 problem+json. A *ProblemError
// (anywhere in the wrap chain) is rendered at its embedded status; any other
// error becomes a 500 whose detail is the error string. This is the single
// boundary seam handlers use instead of mapping errors to statuses themselves.
func WriteError(w http.ResponseWriter, err error) {
	var pe *ProblemError
	if errors.As(err, &pe) {
		WriteProblemWithType(w, pe.Problem.Status, pe.Problem.Type, pe.Problem.Detail)
		return
	}
	WriteProblem(w, http.StatusInternalServerError, err.Error())
}

// StatusTitle returns the canonical HTTP reason phrase for a status code.
func StatusTitle(code int) string {
	text := http.StatusText(code)
	if text == "" {
		return "Unknown Error"
	}
	return text
}
