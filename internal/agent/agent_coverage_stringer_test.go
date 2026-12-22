// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"testing"
)

func TestLoopState_String(t *testing.T) {
	cases := []struct {
		s    LoopState
		want string
	}{
		{StateThinking, "thinking"},
		{StateActing, "acting"},
		{StateObserving, "observing"},
		{StatePersisting, "persisting"},
		{StateReflecting, "reflecting"},
		{StateIdle, "idle"},
		{StateDone, "done"},
		{LoopState(99), "unknown(99)"},
	}
	for _, tc := range cases {
		if got := tc.s.String(); got != tc.want {
			t.Errorf("LoopState(%d).String() = %q, want %q", int(tc.s), got, tc.want)
		}
	}
}
