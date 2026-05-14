package voice

import (
	"strings"
	"testing"
	"time"
)

func TestBuildFFmpegAVFoundationRecordArgsUsesSelectedDevice(t *testing.T) {
	args := buildFFmpegAVFoundationRecordArgs("none:3", 1500*time.Millisecond, "/tmp/input.wav")
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"-f avfoundation",
		"-i none:3",
		"-t 1.500",
		"-ar 16000",
		"-ac 1",
		"-y /tmp/input.wav",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args %q missing %q", joined, want)
		}
	}
}
