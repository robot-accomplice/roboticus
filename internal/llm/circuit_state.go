// Code organization: part of package llm, split from circuit.go (~500-line cap). Holds the
// CircuitState <-> JSON projection so status surfaces never render the raw enum int.
package llm

import "encoding/json"

// String renders the breaker state as its stable lowercase token. There are only three
// states: a breaker that is not open or half-open IS closed — there is no "unknown" state.
// Any unrecognized value resolves to "closed".
func (s CircuitState) String() string {
	switch s {
	case CircuitOpen:
		return "open"
	case CircuitHalfOpen:
		return "half_open"
	default:
		return "closed"
	}
}

// MarshalJSON emits the semantic string so status surfaces render "closed"/"open"/
// "half_open" rather than the raw enum int (which read as "unknown" on the dashboard). The
// in-memory CircuitState int is unchanged, so Go-side comparisons (State == CircuitOpen)
// are unaffected; only the JSON projection gains the meaningful token.
func (s CircuitState) MarshalJSON() ([]byte, error) {
	return json.Marshal(s.String())
}

// UnmarshalJSON accepts either the semantic string or the legacy enum int, so any payload
// round-trips safely after the marshaling change.
func (s *CircuitState) UnmarshalJSON(b []byte) error {
	var str string
	if err := json.Unmarshal(b, &str); err == nil {
		switch str {
		case "open":
			*s = CircuitOpen
		case "half_open", "half-open":
			*s = CircuitHalfOpen
		default:
			*s = CircuitClosed
		}
		return nil
	}
	var n int
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*s = CircuitState(n)
	return nil
}
