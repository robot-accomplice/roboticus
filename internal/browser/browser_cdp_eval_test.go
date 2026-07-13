package browser

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestEvalExceptionText locks security-review finding 1: a Runtime.evaluate result carrying an
// in-page exception (bad/stale selector) yields a failure message, while a clean result does not,
// so browser_type/click cannot report fabricated success when the script actually threw.
func TestEvalExceptionText(t *testing.T) {
	if msg := evalExceptionText(json.RawMessage(`{"result":{"type":"undefined"}}`)); msg != "" {
		t.Fatalf("a clean evaluate result must report no exception, got %q", msg)
	}
	ex := json.RawMessage(`{"exceptionDetails":{"text":"Uncaught","exception":{"description":"TypeError: Cannot set properties of null (setting 'value')"}}}`)
	if msg := evalExceptionText(ex); !strings.Contains(msg, "TypeError") {
		t.Fatalf("in-page exception must surface its description, got %q", msg)
	}
}
