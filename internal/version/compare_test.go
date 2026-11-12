package version

import "testing"

func TestValid(t *testing.T) {
	for v, want := range map[string]bool{
		"1.7.0": true, "v1.7": true, "1.8.0-rc.1": true, "2026.04.10": true,
		"": false, "latest": false, "1.x": false, ">=1.7": false, "1..2": false, "dev": false,
	} {
		if got := Valid(v); got != want {
			t.Errorf("Valid(%q) = %v, want %v", v, got, want)
		}
	}
}
