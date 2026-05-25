package channel

import "testing"

func TestInboundMessageBufferDropsOldestAtCapacity(t *testing.T) {
	buffer := make([]InboundMessage, 0, maxInboundMessageBuffer)
	for i := 0; i < maxInboundMessageBuffer; i++ {
		buffer = appendInboundMessages("test", buffer, InboundMessage{ID: string(rune('a' + i%26))})
	}

	buffer = appendInboundMessages("test", buffer, InboundMessage{ID: "new"})

	if len(buffer) != maxInboundMessageBuffer {
		t.Fatalf("len = %d, want %d", len(buffer), maxInboundMessageBuffer)
	}
	if buffer[len(buffer)-1].ID != "new" {
		t.Fatalf("last message = %q, want new", buffer[len(buffer)-1].ID)
	}
}

func TestPopInboundMessageClearsRetainedSlot(t *testing.T) {
	buffer := []InboundMessage{{ID: "first"}, {ID: "second"}}

	msg, remaining, ok := popInboundMessage(buffer)
	if !ok {
		t.Fatal("popInboundMessage ok = false, want true")
	}
	if msg.ID != "first" {
		t.Fatalf("msg.ID = %q, want first", msg.ID)
	}
	if len(remaining) != 1 || remaining[0].ID != "second" {
		t.Fatalf("remaining = %#v, want second only", remaining)
	}
	if buffer[1].ID != "" {
		t.Fatalf("old tail slot was not cleared: %#v", buffer[1])
	}
}
