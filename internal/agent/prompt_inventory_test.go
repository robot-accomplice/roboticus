package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// TestBuildPromptInventory_DuplicateSectionSurfacesCount is the load-bearing
// test: it encodes WHY this instrumentation exists (Rule 10). A confabulated
// "## Tool Use is duplicated" claim must be falsifiable/provable from recorded
// state. If the capture ever stops recording per-section occurrence counts, a
// real duplication would no longer surface and this test must fail.
func TestBuildPromptInventory_DuplicateSectionSurfacesCount(t *testing.T) {
	prompt := strings.Join([]string{
		"## Immutable User-Agent Contract",
		"- MUST: ground answers in evidence.",
		"",
		"## Tool Use",
		"first tool-use body",
		"",
		"## Active Skills",
		"### Skill 1",
		"skill body",
		"",
		"## Tool Use", // deliberate duplicate — the section-duplication signal
		"second tool-use body",
		"",
	}, "\n")

	inv := BuildPromptInventory(prompt)

	byHeader := map[string]PromptSectionInventory{}
	for _, s := range inv.Sections {
		byHeader[s.Header] = s
	}

	tu, ok := byHeader["## Tool Use"]
	if !ok {
		t.Fatalf("expected a '## Tool Use' section in the inventory, got sections: %+v", inv.Sections)
	}
	if tu.Count != 2 {
		t.Fatalf("duplication must surface: want '## Tool Use' Count==2, got %d", tu.Count)
	}
	// A single-occurrence section must NOT report a duplicate count — otherwise
	// the test could not distinguish a real duplication from a counting bug.
	if c, ok := byHeader["## Immutable User-Agent Contract"]; !ok || c.Count != 1 {
		t.Fatalf("want '## Immutable User-Agent Contract' Count==1, got %+v (ok=%v)", c, ok)
	}

	// duplicate_headers must name exactly the duplicated header so a reader gets
	// the answer at the top level without walking every section.
	if len(inv.DuplicateHeaders) != 1 || inv.DuplicateHeaders[0] != "## Tool Use" {
		t.Fatalf("want DuplicateHeaders == ['## Tool Use'], got %v", inv.DuplicateHeaders)
	}

	// Section bodies are accounted: the two "## Tool Use" occurrences carry
	// distinct bodies, so Chars must be non-zero (a real bloat signal).
	if tu.Chars == 0 {
		t.Fatalf("want non-zero Chars for the '## Tool Use' section bodies, got 0")
	}

	// Nested "### " headers are inventoried at their own level so skill-block
	// growth is visible.
	if s, ok := byHeader["### Skill 1"]; !ok || s.Level != 3 {
		t.Fatalf("want '### Skill 1' at Level 3, got %+v (ok=%v)", s, ok)
	}
}

// TestBuildPromptInventory_HashAndLengthPresent asserts the drift-detection
// fields: a SHA-256 over the (boundary-stripped) prompt and the total length.
// Equal hashes across turns prove no drift; a changed hash localizes drift.
func TestBuildPromptInventory_HashAndLengthPresent(t *testing.T) {
	prompt := "## Section A\nbody a\n## Section B\nbody b\n"
	inv := BuildPromptInventory(prompt)

	if inv.TotalChars != len(prompt) {
		t.Fatalf("want TotalChars==%d, got %d", len(prompt), inv.TotalChars)
	}
	want := sha256.Sum256([]byte(prompt))
	if inv.SHA256 != hex.EncodeToString(want[:]) {
		t.Fatalf("SHA256 mismatch: want %s, got %s", hex.EncodeToString(want[:]), inv.SHA256)
	}
	if inv.SectionCount != 2 {
		t.Fatalf("want SectionCount==2, got %d", inv.SectionCount)
	}

	// The hash must change when the prompt changes (drift is detectable).
	inv2 := BuildPromptInventory(prompt + "## Section C\nbody c\n")
	if inv2.SHA256 == inv.SHA256 {
		t.Fatalf("hash must change when the prompt changes; both were %s", inv.SHA256)
	}
}

// TestBuildPromptInventory_StripsBoundaryNonces proves the inventory never
// records the per-turn [BOUNDARY:<hex>] cryptographic nonces: a prompt carrying
// a marker hashes identically to the same prompt without it, and the marker text
// does not leak into any header. This is the privacy contract for persisting the
// inventory every turn.
func TestBuildPromptInventory_StripsBoundaryNonces(t *testing.T) {
	clean := "## Tool Use\nbody\n"
	withMarker := "[BOUNDARY:deadbeef]## Tool Use\nbody\n"

	invClean := BuildPromptInventory(clean)
	invMarked := BuildPromptInventory(withMarker)

	if invMarked.SHA256 != invClean.SHA256 {
		t.Fatalf("boundary marker must be stripped before hashing: clean=%s marked=%s",
			invClean.SHA256, invMarked.SHA256)
	}
	for _, s := range invMarked.Sections {
		if strings.Contains(s.Header, "BOUNDARY") {
			t.Fatalf("boundary nonce leaked into header %q", s.Header)
		}
	}
}

// TestBuildPromptInventory_RealAssembledPrompt grounds the capture against the
// actual BuildSystemPrompt output (not a hand-rolled string), so the inventory
// keeps working if section text changes. A representative prompt has its core
// sections present exactly once.
func TestBuildPromptInventory_RealAssembledPrompt(t *testing.T) {
	prompt := BuildSystemPrompt(PromptConfig{
		AgentName: "Duncan",
		Version:   "1.3.8",
		Model:     "qwen3:14b",
	})
	inv := BuildPromptInventory(prompt)
	if inv.TotalChars == 0 || inv.SHA256 == "" {
		t.Fatalf("real prompt inventory must carry length+hash, got %+v", inv)
	}
	// No section in a freshly assembled prompt should be duplicated — if one is,
	// that is the exact defect this instrumentation is meant to catch, and the
	// reader should be able to see it without re-deriving from source.
	if len(inv.DuplicateHeaders) != 0 {
		t.Fatalf("freshly assembled prompt has duplicated sections: %v", inv.DuplicateHeaders)
	}
	// The Immutable User-Agent Contract is always section 1.
	var sawContract bool
	for _, s := range inv.Sections {
		if s.Header == "## Immutable User-Agent Contract" {
			sawContract = true
			if s.Count != 1 {
				t.Fatalf("contract section must appear once, got Count==%d", s.Count)
			}
		}
	}
	if !sawContract {
		t.Fatalf("expected the Immutable User-Agent Contract section; headers: %v", headerList(inv))
	}
}

// TestRecordPromptInventory_EmitsEventOncePerTurn verifies the loop seam: the
// inventory is recorded as a system_prompt_assembled event through the inference
// observer, and the one-shot guard prevents re-recording on subsequent ReAct
// iterations within the same turn (the prompt is stable across iterations).
func TestRecordPromptInventory_EmitsEventOncePerTurn(t *testing.T) {
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)
	l := &Loop{}

	req := &llm.Request{Messages: []llm.Message{
		{Role: "system", Content: "## Tool Use\nbody\n## Identity\nself\n", ContextKind: llm.ContextKindSystem},
		{Role: "system", Content: "memory block (must be ignored)", ContextKind: llm.ContextKindMemory},
		{Role: "user", Content: "hi"},
	}}

	l.recordPromptInventory(ctx, req)
	l.recordPromptInventory(ctx, req) // second think pass in the same turn

	var found *observerEvent
	count := 0
	for i := range obs.events {
		if obs.events[i].eventType == "system_prompt_assembled" {
			count++
			found = &obs.events[i]
		}
	}
	if count != 1 {
		t.Fatalf("want exactly one system_prompt_assembled event per turn, got %d", count)
	}
	if found.details["sha256"] == "" || found.details["section_count"] == nil {
		t.Fatalf("event details must carry hash + section_count, got %+v", found.details)
	}
	// The memory block (role system but ContextKind memory) must NOT be folded
	// into the captured system prompt: it would corrupt the inventory and could
	// leak recalled content into the hash.
	sections, _ := found.details["sections"].([]map[string]any)
	for _, s := range sections {
		if h, _ := s["header"].(string); strings.Contains(h, "memory block") {
			t.Fatalf("memory block leaked into prompt inventory: %v", s)
		}
	}
}

// TestRecordPromptInventory_CapturesDynamicSkillGuidance encodes WHY the dynamic-tail capture exists
// (Rule 10): the matched instruction-skill body rides in the DYNAMIC grounding tail (its own
// ContextKindDynamicGrounding message), NOT the stable prefix. Without capturing that band, an RCA
// cannot confirm from recorded state whether the search-strategy skill guidance reached the model on a
// flailing turn. The tail varies per turn, so it must re-record on change and dedup when unchanged.
func TestRecordPromptInventory_CapturesDynamicSkillGuidance(t *testing.T) {
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)
	l := &Loop{}

	tail := "## Active Skill Guidance\nWhen searching within a site, read the page first, then act on a ref.\n## Proof Obligations\ncite sources\n"
	req := &llm.Request{Messages: []llm.Message{
		{Role: "system", Content: "## Identity\nself\n", ContextKind: llm.ContextKindSystem},
		{Role: "system", Content: tail, ContextKind: llm.ContextKindDynamicGrounding},
		{Role: "user", Content: "find a listing"},
	}}

	l.recordPromptInventory(ctx, req)
	l.recordPromptInventory(ctx, req) // unchanged tail on the next think pass must NOT re-record

	dyn := eventsOfType(obs, "dynamic_grounding_assembled")
	if len(dyn) != 1 {
		t.Fatalf("unchanged dynamic tail must record exactly once, got %d", len(dyn))
	}
	if !inventoryHasHeader(dyn[0], "## Active Skill Guidance") {
		t.Fatalf("dynamic-tail inventory must surface '## Active Skill Guidance' so skill delivery is provable from recorded state; sections=%+v", dyn[0].details["sections"])
	}

	// A changed tail (skill guidance dropped this turn) must re-record, the very case an RCA needs to
	// catch: the skill matched on turn 1 but not on turn 5.
	req.Messages[1].Content = "## Proof Obligations\ncite sources\n"
	l.recordPromptInventory(ctx, req)
	if got := len(eventsOfType(obs, "dynamic_grounding_assembled")); got != 2 {
		t.Fatalf("changed dynamic tail must re-record, want 2 events, got %d", got)
	}
}

func eventsOfType(obs *recordingObserver, eventType string) []observerEvent {
	var out []observerEvent
	for i := range obs.events {
		if obs.events[i].eventType == eventType {
			out = append(out, obs.events[i])
		}
	}
	return out
}

func inventoryHasHeader(ev observerEvent, header string) bool {
	sections, _ := ev.details["sections"].([]map[string]any)
	for _, s := range sections {
		if h, _ := s["header"].(string); h == header {
			return true
		}
	}
	return false
}

func headerList(inv PromptInventory) []string {
	out := make([]string, 0, len(inv.Sections))
	for _, s := range inv.Sections {
		out = append(out, s.Header)
	}
	return out
}
