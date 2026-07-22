package daemon

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/agent/memory"
	"roboticus/internal/db"
)

// Parked overflow is a DURABLE, model-readable row retained for the archive window. tool_calls
// already scrubs its equivalent write (tool INPUT is redacted before persistence), but only the
// browser tools scrub their own OUTPUT -- http_fetch, file, mail and MCP-bridge output do not. So
// anything past the context budget would be parked verbatim, which is how a bearer token or session
// cookie from a 256 KiB fetch ends up in a row the model can re-read on demand.
func TestOverflowParker_RedactsCredentialShapesBeforeParking(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/park.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	parker := newScratchpadOverflowParker(store)
	if parker == nil {
		t.Fatal("a parker must exist when a store is configured")
	}

	const secret = "sk-proj-AAAABBBBCCCCDDDDEEEEFFFFGGGGHHHHIIIIJJJJKKKKLLLL"
	payload := "page content before\nAuthorization: Bearer " + secret + "\npage content after"

	if _, err := parker.ParkToolOverflow(ctx, "sess-1", "http_fetch", payload); err != nil {
		t.Fatalf("park: %v", err)
	}

	var parked string
	if err := store.QueryRowContext(ctx,
		`SELECT content FROM working_memory WHERE entry_type = ?`, memory.EntryScratchpad).Scan(&parked); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if strings.Contains(parked, secret) {
		t.Errorf("a credential was parked VERBATIM into a durable, model-readable row:\n%s", parked)
	}
	// It must still be useful: the surrounding content is what the agent parked it for.
	if !strings.Contains(parked, "page content after") {
		t.Errorf("redaction destroyed the payload it was protecting:\n%s", parked)
	}
}
