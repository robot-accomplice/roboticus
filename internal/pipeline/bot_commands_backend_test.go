package pipeline

import "testing"

// /status must render the live chat-host offload backend readably (GPU/Vulkan, Metal,
// CPU) and pass an unknown value through unchanged rather than dropping it.
func TestChatBackendDisplay(t *testing.T) {
	cases := map[string]string{
		"vulkan-gpu": "GPU (Vulkan)",
		"metal":      "GPU (Metal)",
		"cpu":        "CPU",
		"weird":      "weird",
	}
	for in, want := range cases {
		if got := chatBackendDisplay(in); got != want {
			t.Errorf("chatBackendDisplay(%q) = %q, want %q", in, got, want)
		}
	}
}
