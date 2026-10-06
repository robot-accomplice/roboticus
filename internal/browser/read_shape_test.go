package browser

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// realEnvelope wraps the constructed fixture in the CDP envelope cdpReadPage actually returns, so the
// shaper is exercised against the real payload SHAPE rather than a convenient one. The shape is the
// contract under test; the page content never was, which is why the fixture is built, not captured.
func realEnvelope(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/readpage_listing_search.json")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("fixture decode: %v", err)
	}
	env := map[string]any{"result": map[string]any{"type": "object", "value": value}}
	out, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The point of the whole exercise: the control that commits the task must be in what the model
// reads. Previously the payload was cut at a byte offset in DOM order, so on any page whose element
// list ran past the cut, the controls that gate progress were the first thing dropped.
func TestShapeReadPage_SurfacesTheControlThatCommitsTheTask(t *testing.T) {
	shaped, ok := ShapeReadPageForModel(realEnvelope(t), 20000)
	if !ok {
		t.Fatal("a real read_page payload must be recognized as one")
	}
	if !strings.Contains(shaped, `"Apply"`) {
		t.Fatal("the Apply button is absent from what the model reads")
	}
	// And it must be near the top, not buried behind the listing and the footer.
	applyLine := strings.Index(shaped, `"Apply"`)
	position := strings.Count(shaped[:applyLine], "\n")
	if position > 20 {
		t.Errorf("Apply rendered at line %d; it must surface in the first screenful", position)
	}
	t.Logf("Apply at line %d of %d", position, strings.Count(shaped, "\n"))
}

// The byte win, measured against the real payload rather than asserted.
func TestShapeReadPage_CostsFarLessThanTheRawEnvelope(t *testing.T) {
	raw := realEnvelope(t)
	shaped, ok := ShapeReadPageForModel(raw, 20000)
	if !ok {
		t.Fatal("not recognized")
	}
	if len(shaped) >= len(raw) {
		t.Errorf("shaped output (%d) is not smaller than the raw envelope (%d)", len(shaped), len(raw))
	}
	t.Logf("raw envelope %d bytes -> shaped %d bytes (%.0f%% of original)",
		len(raw), len(shaped), 100*float64(len(shaped))/float64(len(raw)))
}

// The budget is a budget. The previous cut at least honoured that; a shaper that overshoots would
// trade one context problem for another.
func TestShapeReadPage_RespectsTheBudget(t *testing.T) {
	raw := realEnvelope(t)
	for _, budget := range []int{400, 800, 2000, 6000, 20000} {
		shaped, ok := ShapeReadPageForModel(raw, budget)
		if !ok {
			t.Fatalf("budget %d: not recognized", budget)
		}
		if len(shaped) > budget {
			t.Errorf("budget %d: produced %d bytes", budget, len(shaped))
		}
	}
}

// Every rendered element must carry its ref. An element the model can see but cannot name is worse
// than one it never saw: it will try to act on it and fail.
func TestShapeReadPage_EveryRenderedElementCarriesItsRef(t *testing.T) {
	shaped, _ := ShapeReadPageForModel(realEnvelope(t), 20000)
	for _, line := range strings.Split(shaped, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "url:") || strings.HasPrefix(line, "title:") ||
			strings.HasPrefix(line, "[") || strings.Contains(line, "interactive elements") {
			continue
		}
		if !strings.HasPrefix(line, "e") {
			t.Errorf("element line without a leading ref: %q", line)
		}
	}
}

// Omission must be DECLARED, and must say the omitted elements are still reachable. A reader told
// only "truncated" cannot tell whether what it needs is missing; one that believes an omitted
// element is unreachable will re-read the page instead of asking for it -- the exact churn this
// line of work exists to remove.
func TestShapeReadPage_DeclaresOmissionAndThatRefsRemainUsable(t *testing.T) {
	shaped, _ := ShapeReadPageForModel(realEnvelope(t), 900) // forces heavy omission
	if !strings.Contains(shaped, "not shown") {
		t.Errorf("omission was silent:\n%s", shaped)
	}
	if !strings.Contains(shaped, "still clickable") {
		t.Errorf("the notice must say omitted refs remain usable, or the agent re-reads instead of asking:\n%s", shaped)
	}
}

// browser_evaluate shares the scrub path. A non-page payload must be DECLINED so the caller falls
// back to the plain clamp, rather than rendered as if it were a page.
func TestShapeReadPage_DeclinesNonPagePayloads(t *testing.T) {
	for _, payload := range []string{
		`{"result":{"type":"string","value":"just an eval result"}}`,
		`{"result":{"value":{"url":"x","title":"y","elements":[]}}}`,
		`not json at all`,
		`{}`,
	} {
		if _, ok := ShapeReadPageForModel([]byte(payload), 20000); ok {
			t.Errorf("payload was wrongly treated as a page read: %s", payload)
		}
	}
}

// The page's own identity leads the output. Without it the element list is a set of controls with
// no statement of what page they belong to.
func TestShapeReadPage_LeadsWithPageIdentity(t *testing.T) {
	shaped, _ := ShapeReadPageForModel(realEnvelope(t), 20000)
	if !strings.HasPrefix(shaped, "url: https://www.example-target.test") {
		t.Errorf("output must lead with the page url, got: %q", shaped[:60])
	}
	if !strings.Contains(shaped, "title:") {
		t.Error("output must carry the page title")
	}
}
