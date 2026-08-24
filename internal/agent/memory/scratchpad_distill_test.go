package memory

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type stubDistiller struct {
	findings []DistilledFinding
	err      error
	calls    int
}

func (s *stubDistiller) DistillScratchpad(_ context.Context, _ []string) ([]DistilledFinding, error) {
	s.calls++
	return s.findings, s.err
}

// archivePad writes a pad and archives it, returning the archived row.
func archivePad(t *testing.T, mm *Manager, ctx context.Context, content string) ArchivedScratchpad {
	t.Helper()
	if _, err := mm.WriteScratchpad(ctx, "s1", "t1", content, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := mm.ArchiveScratchpad(ctx, "s1", "t1", "run ended"); err != nil {
		t.Fatal(err)
	}
	pads, err := mm.LoadArchivedScratchpads(ctx, "s1", "t1")
	if err != nil || len(pads) == 0 {
		t.Fatalf("setup: pads=%d err=%v", len(pads), err)
	}
	return pads[len(pads)-1]
}

// Routing is CODE's decision: the model says what KIND of thing it found, and the destination
// table says where that kind lives. A fact and a lesson must land in different stores.
func TestScratchpadDistill_RoutesEachKindToItsOwnStore(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	pad := archivePad(t, mm, ctx, "example-target.test requires a supporting document; the apply button is behind the login wall")

	d := &stubDistiller{findings: []DistilledFinding{
		{Kind: DistillFact, Key: "example-target.test.supporting_document_required", Value: "example-target.test applications require a supporting document"},
		{Kind: DistillLesson, Key: "apply_via_example_target", Value: "log in before opening the listing, or the apply button is absent"},
		{Kind: DistillDiscard, Key: "scratch", Value: "was on step 3"},
	}}
	routing, err := mm.DistillArchivedScratchpad(ctx, d, pad)
	if err != nil {
		t.Fatalf("distill: %v", err)
	}
	if len(routing.Routed) != 2 {
		t.Fatalf("routed %d findings, want 2 (the fact and the lesson): %+v", len(routing.Routed), routing.Routed)
	}
	dest := map[string]string{}
	for _, r := range routing.Routed {
		dest[r.Kind] = r.Destination
	}
	if dest[DistillFact] != destSemanticMemory {
		t.Errorf("a fact must go to semantic memory, went to %q", dest[DistillFact])
	}
	if dest[DistillLesson] != destProceduralMemory {
		t.Errorf("a lesson must go to procedural memory, went to %q", dest[DistillLesson])
	}

	// The writes must be REAL, not just recorded as intended.
	var facts, lessons int
	_ = mm.store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM semantic_memory WHERE category = 'scratchpad_distilled'`).Scan(&facts)
	_ = mm.store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM procedural_memory WHERE name = 'apply_via_example_target'`).Scan(&lessons)
	if facts != 1 || lessons != 1 {
		t.Errorf("durable writes did not land: semantic=%d procedural=%d", facts, lessons)
	}
}

// A DISTILLED LESSON IS UNTRUSTED CONTENT, and it was the one branch nobody scrubbed.
//
// Both branches distil the same thing: a model's reading of an archived pad whose body carries tool
// output and page text. The fact branch was protected only because it happened to route through
// storeSemanticMemory, a sink the enumeration gate watches; the lesson branch wrote straight into
// procedural_memory with a bare INSERT, so a bearer token echoed into a pad became a permanent,
// model-readable row. The gate could not see it, because a raw INSERT is not a named sink.
//
// procedural_memory is read back into context (memory_recall, memory_search, the procedural
// retrieval tier), so this is a crossing, not merely a write.
//
// MUTATION PROOF: drop either redact.Credentials call in storeProceduralMemory and this fails.
func TestScratchpadDistill_ALessonIsScrubbedBeforeItBecomesPermanent(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	pad := archivePad(t, mm, ctx, "the API answered once the header was right")

	const leaked = "sk-live-abcdefghijklmnopqrstuvwxyz0123456789"
	d := &stubDistiller{findings: []DistilledFinding{{
		Kind:  DistillLesson,
		Key:   "call_the_billing_api",
		Value: "send Authorization: Bearer " + leaked + " on every request",
	}}}
	if _, err := mm.DistillArchivedScratchpad(ctx, d, pad); err != nil {
		t.Fatalf("distill: %v", err)
	}

	var steps string
	if err := mm.store.QueryRowContext(ctx,
		`SELECT steps FROM procedural_memory WHERE name = 'call_the_billing_api'`).Scan(&steps); err != nil {
		t.Fatalf("the lesson must still be stored, just without the secret: %v", err)
	}
	if strings.Contains(steps, leaked) {
		t.Errorf("a credential distilled out of a pad must never reach permanent, model-readable "+
			"memory; procedural_memory.steps = %q", steps)
	}
	if steps == "" {
		t.Error("scrubbing must redact the secret, not discard the lesson: the procedure is the value")
	}
}

// Discarding is the COMMON outcome and must not be mistaken for a failure: most of a finished
// scratchpad is scaffolding. It is recorded as declined, with the reason, so a run that genuinely
// found nothing is distinguishable from a router that silently dropped everything.
func TestScratchpadDistill_DiscardIsRecordedNotSilent(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	pad := archivePad(t, mm, ctx, "was on step 3 of the form")
	d := &stubDistiller{findings: []DistilledFinding{{Kind: DistillDiscard, Key: "x", Value: "y"}}}

	routing, err := mm.DistillArchivedScratchpad(ctx, d, pad)
	if err != nil {
		t.Fatalf("distill: %v", err)
	}
	if len(routing.Routed) != 0 || len(routing.Declined) != 1 {
		t.Fatalf("routing = %+v, want nothing routed and one declined", routing)
	}
	if routing.Declined[0].Reason == "" {
		t.Error("a declined finding must record WHY, or a dropped finding is indistinguishable from none found")
	}
}

// Structure has no durable home until the agent vault knowledge graph (KOP-34 (#266)) exists. It must be
// DECLINED with that reason rather than misfiled into a store that cannot represent it: a
// misfiled finding has to be migrated back out later, and the pad body keeps it recoverable.
func TestScratchpadDistill_StructureIsDeclinedNotMisfiled(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	pad := archivePad(t, mm, ctx, "the example-target.test link graph")
	d := &stubDistiller{findings: []DistilledFinding{
		{Kind: DistillStructure, Key: "example-target.test.linkmap", Value: "search -> listing -> apply"},
	}}

	routing, err := mm.DistillArchivedScratchpad(ctx, d, pad)
	if err != nil {
		t.Fatalf("distill: %v", err)
	}
	if len(routing.Routed) != 0 {
		t.Fatalf("structure has no destination yet and must not be routed: %+v", routing.Routed)
	}
	if len(routing.Declined) != 1 || !strings.Contains(routing.Declined[0].Reason, "266") {
		t.Fatalf("the decline must name the missing destination: %+v", routing.Declined)
	}
	var misfiled int
	_ = mm.store.QueryRowContext(ctx, `SELECT COUNT(*) FROM semantic_memory`).Scan(&misfiled)
	if misfiled != 0 {
		t.Errorf("structure was misfiled into semantic memory (%d rows)", misfiled)
	}
	// The body must survive so the finding is recoverable when KOP-34 (#266) lands.
	after, _ := mm.LoadArchivedScratchpads(ctx, "s1", "t1")
	if len(after) != 1 || !strings.Contains(after[0].Content, "link graph") {
		t.Error("a declined structure finding must stay recoverable from the archive")
	}
}

// An unrecognized kind is DECLINED, never guessed at. Writing a misclassified finding into
// permanent memory is the failure that matters here, and nothing downstream corrects it.
func TestScratchpadDistill_UnknownKindIsRefusedNotGuessed(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	pad := archivePad(t, mm, ctx, "something")
	d := &stubDistiller{findings: []DistilledFinding{{Kind: "vibes", Key: "k", Value: "v"}}}

	routing, err := mm.DistillArchivedScratchpad(ctx, d, pad)
	if err != nil {
		t.Fatalf("distill: %v", err)
	}
	if len(routing.Routed) != 0 {
		t.Errorf("an unrecognized kind must not be routed anywhere: %+v", routing.Routed)
	}
	var written int
	_ = mm.store.QueryRowContext(ctx, `SELECT COUNT(*) FROM semantic_memory`).Scan(&written)
	if written != 0 {
		t.Errorf("an unrecognized kind reached permanent memory (%d rows)", written)
	}
}

// Extraction is judgment work. With no distiller configured it must REFUSE, not fall back to a
// heuristic: guessing which findings are durable and writing them into permanent memory is worse
// than not distilling at all.
func TestScratchpadDistill_RefusesWithoutAModel(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	pad := archivePad(t, mm, ctx, "content")
	if _, err := mm.DistillArchivedScratchpad(ctx, nil, pad); err == nil {
		t.Error("distillation without a distiller must refuse rather than guess")
	}
}

// A pad is distilled ONCE. Re-running would duplicate durable writes, quietly inflating memory
// with copies of the same finding every time the maintenance pass runs.
func TestScratchpadDistill_IsNotRepeatedOnAnAlreadyDistilledPad(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	pad := archivePad(t, mm, ctx, "a fact worth keeping")
	d := &stubDistiller{findings: []DistilledFinding{{Kind: DistillFact, Key: "k", Value: "v"}}}

	if _, err := mm.DistillArchivedScratchpad(ctx, d, pad); err != nil {
		t.Fatal(err)
	}
	after, _ := mm.LoadArchivedScratchpads(ctx, "s1", "t1")
	if len(after) != 1 || after[0].State != ScratchpadDistilled {
		t.Fatalf("pad was not marked distilled: %+v", after)
	}
	if _, err := mm.DistillArchivedScratchpad(ctx, d, after[0]); err != nil {
		t.Fatal(err)
	}
	if d.calls != 1 {
		t.Errorf("the distiller ran %d times; an already-distilled pad must not be re-extracted", d.calls)
	}
}

// A distiller error must surface, never be swallowed into "nothing durable was found" -- that
// would silently mark the pad distilled and make its content unreachable to a later, working pass.
func TestScratchpadDistill_ModelErrorSurfaces(t *testing.T) {
	mm, ctx := scratchpadManager(t)
	pad := archivePad(t, mm, ctx, "content")
	d := &stubDistiller{err: errors.New("provider unavailable")}

	if _, err := mm.DistillArchivedScratchpad(ctx, d, pad); err == nil {
		t.Fatal("a distiller failure must surface")
	}
	after, _ := mm.LoadArchivedScratchpads(ctx, "s1", "t1")
	if after[0].State == ScratchpadDistilled {
		t.Error("a failed distillation must NOT mark the pad distilled; its content would become unreachable")
	}
}

// Malformed model output is refused wholesale. A partial parse would write half-understood
// findings into permanent memory.
func TestParseDistilledFindings_RefusesMalformedOutput(t *testing.T) {
	if _, err := ParseDistilledFindings("I think there were some facts"); err == nil {
		t.Error("output with no JSON array must be refused")
	}
	if _, err := ParseDistilledFindings(`here you go: [{"kind": "fact", ...broken]`); err == nil {
		t.Error("invalid JSON must be refused rather than salvaged")
	}
	got, err := ParseDistilledFindings("Sure:\n[{\"kind\":\"fact\",\"key\":\"k\",\"value\":\"v\"}]\nHope that helps.")
	if err != nil {
		t.Fatalf("valid JSON wrapped in prose must parse: %v", err)
	}
	if len(got) != 1 || got[0].Key != "k" {
		t.Errorf("parsed = %+v", got)
	}
}
