package daemon

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/agent/memory"
	"roboticus/internal/core"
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

// F-QA-3: the measured behaviour was the SAME oversized result returned repeatedly -- 256 KiB
// byte-identical ten times. Writing a row per call would relocate that duplication into SQLite
// rather than remove it, and reading the tag back would concatenate every copy into one oversized
// result that the budget then bounds and RE-PARKS: a loop that grows on each traversal.
func TestOverflowParker_IdenticalContentIsParkedOnce(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/dedup.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()
	parker := newScratchpadOverflowParker(store)

	payload := strings.Repeat("identical overflow content ", 500)
	for i := 0; i < 10; i++ {
		if _, err := parker.ParkToolOverflow(ctx, "s1", "http_fetch", payload); err != nil {
			t.Fatalf("park %d: %v", i, err)
		}
	}
	var rows int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM working_memory WHERE entry_type = ?`, memory.EntryScratchpad).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Errorf("10 identical parks produced %d rows, want 1: the duplication was relocated, not removed", rows)
	}
	// Different content must still park.
	if _, err := parker.ParkToolOverflow(ctx, "s1", "http_fetch", payload+" and something new"); err != nil {
		t.Fatal(err)
	}
	_ = store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM working_memory WHERE entry_type = ?`, memory.EntryScratchpad).Scan(&rows)
	if rows != 2 {
		t.Errorf("distinct content must still park (%d rows, want 2)", rows)
	}
}

// F-AU-3: working_memory is deliberately age-exempt in retention (session-owned lifecycle), so
// without a cap an active session fetching many DIFFERENT oversized things grows it without bound.
// Refusing is honest -- the caller's notice then tells the agent to narrow its request rather than
// believe in a retrieval path that is silently full.
func TestOverflowParker_BoundsWhatOneTaskMayPark(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/cap.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()
	parker := newScratchpadOverflowParker(store)

	var lastErr error
	for i := 0; i < core.MaxParkedOverflowPerTask+5; i++ {
		if _, err := parker.ParkToolOverflow(ctx, "s1", "http_fetch", fmt.Sprintf("distinct payload %d", i)); err != nil {
			lastErr = err
		}
	}
	if lastErr == nil {
		t.Fatal("parking past the cap must fail loudly, not grow without bound")
	}
	if !strings.Contains(lastErr.Error(), "narrow the request") {
		t.Errorf("the refusal must tell the agent what to do instead: %v", lastErr)
	}
	var rows int
	_ = store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM working_memory WHERE entry_type = ?`, memory.EntryScratchpad).Scan(&rows)
	if rows > core.MaxParkedOverflowPerTask {
		t.Errorf("parked %d rows, cap is %d", rows, core.MaxParkedOverflowPerTask)
	}
}
