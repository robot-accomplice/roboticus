package memory

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/redact"
)

// These tests encode WHY the scrub lives at the sink rather than at the callers.
//
// Redaction had been added three times in this codebase, each time at whichever call site the author
// was holding, and each time the siblings were missed. A test that only proved "ScratchpadTool.Execute
// redacts" would have passed happily while the same content arrived unredacted through distillation,
// through IngestTurn, and through PromoteSessionSummary. So these tests call the SINKS directly with
// no tool and no caller involved: what is being asserted is that the property holds no matter who
// writes, which is the only form of the claim that stays true when someone adds a caller next month.

const probeAPIKey = "sk-livetestkey0123456789abcdefghij"

func redactionManager(t *testing.T) (*Manager, context.Context) {
	t.Helper()
	store, err := db.Open(t.TempDir() + "/redact.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return &Manager{store: store}, context.Background()
}

// A pad body is durable, is read back into later turns, and can be promoted into permanent memory by
// distillation. A key the agent read off a page and parked would therefore outlive the task that saw
// it, and would be handed back to the model in sessions that have nothing to do with that page.
func TestScratchpadSink_ScrubsCredentialsWhoeverWrites(t *testing.T) {
	mm, ctx := redactionManager(t)
	if _, err := mm.WriteScratchpad(ctx, "s1", "t1", "auth header uses "+probeAPIKey+" for the API", nil); err != nil {
		t.Fatalf("write: %v", err)
	}
	pads, err := mm.ReadScratchpad(ctx, "s1", "t1", nil)
	if err != nil || len(pads) != 1 {
		t.Fatalf("read: %v (%d pads)", err, len(pads))
	}
	if strings.Contains(pads[0].Content, probeAPIKey) {
		t.Errorf("the credential survived into a durable pad: %q", pads[0].Content)
	}
	// The surrounding text must survive, or the scrub has destroyed the note it was protecting.
	if !strings.Contains(pads[0].Content, "auth header uses") {
		t.Errorf("scrub took the legitimate content with it: %q", pads[0].Content)
	}
}

// semantic_memory is PERMANENT and is surfaced into future sessions indefinitely, which makes it the
// worst possible resting place for a credential. This asserts it at the sink because three separate
// callers feed it and none of them redacted.
func TestSemanticMemorySink_ScrubsCredentialsBeforePermanentWrite(t *testing.T) {
	mm, ctx := redactionManager(t)
	mm.storeSemanticMemory(ctx, "knowledge", "probe", "the staging token is "+probeAPIKey, ProvenanceAsserted)

	var got string
	if err := mm.store.QueryRowContext(ctx,
		`SELECT value FROM semantic_memory WHERE category='knowledge' AND key='probe'`).Scan(&got); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if strings.Contains(got, probeAPIKey) {
		t.Errorf("the credential is now permanent and cross-session: %q", got)
	}
	if !strings.Contains(got, "the staging token is") {
		t.Errorf("scrub took the legitimate fact with it: %q", got)
	}
}

// The other half of the contract, and the reason the sinks call Credentials rather than RedactSecrets.
//
// RedactSecrets also scrubs the operator's IDENTITY values, which is right for content arriving from
// an untrusted page and catastrophic for the agent's own memory: "the operator lives in Springfield" would
// come back as "[REDACTED] lives in [REDACTED]". That is not a safer memory, it is a destroyed one,
// and it overrides the operator's autonomy over where their own data lives. If someone later
// "hardens" these sinks to RedactSecrets, this test is what says no.
func TestMemorySinks_DoNotScrubOperatorIdentity(t *testing.T) {
	redact.RegisterIdentityValues([]string{"Springfield"})
	t.Cleanup(func() { redact.RegisterIdentityValues(nil) })

	mm, ctx := redactionManager(t)
	const fact = "the operator lives in Springfield"

	if _, err := mm.WriteScratchpad(ctx, "s1", "t1", fact, nil); err != nil {
		t.Fatalf("write: %v", err)
	}
	pads, err := mm.ReadScratchpad(ctx, "s1", "t1", nil)
	if err != nil || len(pads) != 1 {
		t.Fatalf("read: %v (%d pads)", err, len(pads))
	}
	if !strings.Contains(pads[0].Content, "Springfield") {
		t.Errorf("scratchpad sink scrubbed the operator's own fact: %q", pads[0].Content)
	}

	mm.storeSemanticMemory(ctx, "knowledge", "home", fact, ProvenanceAsserted)
	var got string
	if err := mm.store.QueryRowContext(ctx,
		`SELECT value FROM semantic_memory WHERE category='knowledge' AND key='home'`).Scan(&got); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if !strings.Contains(got, "Springfield") {
		t.Errorf("semantic memory scrubbed the operator's own fact: %q", got)
	}
}
