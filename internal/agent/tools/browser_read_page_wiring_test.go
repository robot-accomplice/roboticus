package tools

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"roboticus/internal/browser"
)

// stubReadPageActuator returns a captured real read_page envelope. It exists so the tool's Execute
// path can be driven end to end without a browser: the point of these tests is the WIRING between
// Execute and the shaper, which no amount of testing the shaper in isolation establishes.
type stubReadPageActuator struct{ data json.RawMessage }

func (s *stubReadPageActuator) Start() error { return nil }
func (s *stubReadPageActuator) Execute(_ context.Context, _ *browser.BrowserAction) browser.ActionResult {
	return browser.ActionResult{Success: true, Data: s.data}
}
func (s *stubReadPageActuator) CurrentRefs() []string { return nil }
func (s *stubReadPageActuator) CurrentURL() string {
	return "https://www.example-target.test/en/listings/?location=geneva&term=economic"
}

// realReadPageEnvelope wraps the constructed fixture in the CDP envelope cdpReadPage actually returns.
// The fixture reproduces the structural census of a real search page (144 elements, a nameless button
// that is the search control, boilerplate chrome), because that census is what the ordering depends
// on. Built rather than captured: a committed capture carries the live page content along with it.
func realReadPageEnvelope(t *testing.T) json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile("../../browser/testdata/readpage_listing_search.json")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("fixture decode: %v", err)
	}
	out, err := json.Marshal(map[string]any{"result": map[string]any{"type": "object", "value": value}})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// THE WIRING TEST. Drive the real tool and assert the OUTPUT is salience-ordered.
//
// 5a349179 fixed "the salience ranker has zero production call sites" -- dead code -- by wiring it
// into scrubBrowserDataAsPage, and verified the wiring by grep. So the fix reproduced the original
// defect one layer up: the ranker was called, and nothing would have noticed when it stopped being.
// Neutralising the call site left both packages green (KOP-97 (#331)).
//
// The unit tests on the shaper and the ranker are genuinely strong. They just test a function that
// could become orphaned without failing, which is the difference between testing a component and
// testing that the product uses it.
func TestBrowserReadPage_OutputIsSalienceOrderedNotDOMOrder(t *testing.T) {
	tool := &BrowserReadPageTool{}
	res, err := tool.Execute(context.Background(),
		"{}", &Context{Browser: &stubReadPageActuator{data: realReadPageEnvelope(t)}})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	out := res.Output
	apply := strings.Index(out, "Apply")
	if apply < 0 {
		t.Fatalf("the control that gates progress is absent from the model-facing output entirely:\n%s", firstLines(out, 20))
	}
	// "Skip to content" is the first element in DOM order and is pure chrome. If it precedes the
	// control that actually advances the task, the output is raw DOM order and the ranker is not
	// reaching the model -- which is exactly what a disconnected call site looks like from here.
	if skip := strings.Index(out, "Skip to content"); skip >= 0 && skip < apply {
		t.Errorf("output is in DOM order: %q precedes the Apply control, so the salience ranker is not wired into the tool", "Skip to content")
	}
}

// The other half of the shaping contract, asserted at the tool rather than at the shaper: the model
// -facing output must stay within the budget, and the METADATA must keep the full valid JSON for
// machine consumers (replay fingerprinting, RCA). Shipping an invalid json.RawMessage breaks
// downstream Unmarshal, so a shaper that clipped the metadata would be a silent RCA outage.
func TestBrowserReadPage_OutputIsBoundedAndMetadataStaysCompleteJSON(t *testing.T) {
	tool := &BrowserReadPageTool{}
	res, err := tool.Execute(context.Background(),
		"{}", &Context{Browser: &stubReadPageActuator{data: realReadPageEnvelope(t)}})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	if len(res.Output) > maxBrowserOutputChars {
		t.Errorf("model-facing output is %d chars, over the %d budget", len(res.Output), maxBrowserOutputChars)
	}
	if !json.Valid(res.Metadata) {
		t.Error("metadata is not valid JSON; downstream Unmarshal in replay-fingerprint / RCA would fail")
	}
	var env struct {
		Result struct {
			Value struct {
				Elements []map[string]any `json:"elements"`
			} `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(res.Metadata, &env); err != nil {
		t.Fatalf("metadata decode: %v", err)
	}
	// The output is shaped and bounded; the metadata is not. A metadata that had been reduced to the
	// same subset would leave nothing holding the complete record of what the page contained.
	if len(env.Result.Value.Elements) < 100 {
		t.Errorf("metadata kept only %d elements; it must carry the FULL page for machine consumers", len(env.Result.Value.Elements))
	}
}

func firstLines(s string, n int) string {
	lines := strings.SplitN(s, "\n", n+1)
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}
