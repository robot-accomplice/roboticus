package llm

import (
	"encoding/json"
	"testing"
)

func TestCircuitState_JSONIsSemanticNeverUnknown(t *testing.T) {
	want := map[CircuitState]string{
		CircuitClosed:    `"closed"`,
		CircuitOpen:      `"open"`,
		CircuitHalfOpen:  `"half_open"`,
		CircuitState(99): `"closed"`, // any non-open/half value is closed, never "unknown"
	}
	for st, w := range want {
		b, err := json.Marshal(st)
		if err != nil || string(b) != w {
			t.Errorf("Marshal(%d) = %s (err %v), want %s", st, b, err, w)
		}
	}
	// Round-trips from both the semantic string and the legacy enum int.
	var s CircuitState
	if json.Unmarshal([]byte(`"open"`), &s); s != CircuitOpen {
		t.Errorf("unmarshal \"open\" -> %d", s)
	}
	if json.Unmarshal([]byte(`0`), &s); s != CircuitClosed {
		t.Errorf("unmarshal 0 -> %d", s)
	}
}
