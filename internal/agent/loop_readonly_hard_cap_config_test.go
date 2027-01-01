package agent

import (
	"testing"

	"roboticus/internal/core"
)

func TestEffectiveReadOnlyHardCap_Configurable(t *testing.T) {
	tests := []struct {
		name                   string
		maxReadOnlyExploration int
		readOnlyHardCap        int
		want                   int
	}{
		{
			name:                   "auto derives 3x exploration default",
			maxReadOnlyExploration: core.DefaultMaxReadOnlyExploration,
			readOnlyHardCap:        0,
			want:                   core.DefaultReadOnlyHardCapMultiplier * core.DefaultMaxReadOnlyExploration,
		},
		{
			name:                   "explicit positive cap overrides multiplier",
			maxReadOnlyExploration: 4,
			readOnlyHardCap:        6,
			want:                   6,
		},
		{
			name:                   "negative cap disables hard cap even when exploration streak is set",
			maxReadOnlyExploration: 4,
			readOnlyHardCap:        -1,
			want:                   0,
		},
		{
			name:                   "explicit positive cap still enforces when streak guard is disabled",
			maxReadOnlyExploration: 0,
			readOnlyHardCap:        6,
			want:                   6,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			l := &Loop{config: LoopConfig{
				MaxReadOnlyExploration: tc.maxReadOnlyExploration,
				ReadOnlyHardCap:        tc.readOnlyHardCap,
			}}
			if got := l.effectiveReadOnlyHardCap(); got != tc.want {
				t.Fatalf("effectiveReadOnlyHardCap() = %d, want %d", got, tc.want)
			}
		})
	}
}
