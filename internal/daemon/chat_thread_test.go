package daemon

import (
	"runtime"
	"testing"
)

// TestChatThreadCount pins the strixfeind P1 fix: the chat sidecar's generation
// threads scale to the host instead of a fixed 4, so a large model on a many-core
// machine isn't pinned to 4 cores (which made a 30B miss the inference deadline and
// open the bundled-chat breaker). Floored for small hosts; ~physical cores on
// hyperthreaded x86 via NumCPU()/2.
func TestChatThreadCount(t *testing.T) {
	got := chatThreadCount()
	if got < chatThreadsFloor {
		t.Errorf("chatThreadCount()=%d must be >= floor %d", got, chatThreadsFloor)
	}
	want := runtime.NumCPU() / 2
	if want < chatThreadsFloor {
		want = chatThreadsFloor
	}
	if got != want {
		t.Errorf("chatThreadCount()=%d, want max(floor, NumCPU/2)=%d", got, want)
	}
	// The regression: on a many-core host it MUST scale beyond the old fixed 4.
	if runtime.NumCPU() >= 10 && got <= 4 {
		t.Errorf("on a %d-core host threads must scale beyond 4, got %d (the strixfeind bug)", runtime.NumCPU(), got)
	}
}
