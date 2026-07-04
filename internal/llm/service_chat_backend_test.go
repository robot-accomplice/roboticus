package llm

import "testing"

// The chat-host backend accessor must round-trip the live ACTIVE backend the daemon
// publishes when the sidecar serves (vulkan-gpu/metal/cpu) and return "" before any
// report -- /status relies on "" meaning "no bundled host reported" and a concrete value
// meaning the live backend (not the configured GpuLayers). A later serve overwrites.
func TestService_ChatHostBackend(t *testing.T) {
	s := &Service{}
	if got := s.ChatHostBackend(); got != "" {
		t.Fatalf("unset backend must be empty, got %q", got)
	}
	s.SetChatHostBackend("vulkan-gpu")
	if got := s.ChatHostBackend(); got != "vulkan-gpu" {
		t.Fatalf("after set: got %q want vulkan-gpu", got)
	}
	s.SetChatHostBackend("cpu") // a later serve (restart / GPU fallback) overwrites
	if got := s.ChatHostBackend(); got != "cpu" {
		t.Fatalf("after overwrite: got %q want cpu", got)
	}
}
