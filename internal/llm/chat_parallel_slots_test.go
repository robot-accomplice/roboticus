package llm

import "testing"

// The bundled chat host runs SERIAL: exactly one inference slot, so concurrent turns
// queue client-side onto the single slot rather than contending for compute on one
// CPU-bound local model (which times out under burst). The provider's MaxConcurrency
// must equal the slot count so the client-side cap and llama-server's --parallel agree.
func TestChatHostIsSerial(t *testing.T) {
	if SidecarChatSlots != 1 {
		t.Fatalf("SidecarChatSlots = %d, want 1 (serial)", SidecarChatSlots)
	}
	p := SidecarChatProvider(DefaultChatSidecarPort)
	if p.MaxConcurrency != SidecarChatSlots {
		t.Fatalf("chat provider MaxConcurrency = %d, want %d (single source of truth)", p.MaxConcurrency, SidecarChatSlots)
	}
}
