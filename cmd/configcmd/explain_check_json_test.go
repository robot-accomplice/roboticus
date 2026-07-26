package configcmd

import (
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"roboticus/internal/selfknowledge"
)

// The structured report must carry the answer and the verdict in FULL.
//
// THE DEFECT THIS CLOSES: the global --json flag was accepted and ignored, so this command emitted
// prose to anything parsing it. The consequence was not merely a broken contract. With no machine
// output, a live diagnosis of a failing sweep was run off the HUMAN report, whose answers are
// truncated for readability, and a wrong hypothesis about the grader survived several steps because
// the evidence that would have refuted it had been elided by the renderer.
//
// So the assertion is specifically that a long answer survives whole. A report that carried only a
// preview would satisfy "emits JSON" while leaving the original defect in place.
func TestEmitExplainCheckJSON_CarriesFullAnswerAndVerdict(t *testing.T) {
	longAnswer := "The configuration setting `server.port` " + strings.Repeat("and more detail ", 60) + "END_MARKER"
	report := selfknowledge.Report{
		Total: 489, Asked: 2, Passed: 1,
		Sampled: []string{"server.port", "agent.name"},
		Misses: []selfknowledge.Miss{{
			TOMLPath: "server.port",
			Answer:   longAnswer,
			Reason:   "does not convey the purpose",
		}},
	}

	out, err := captureStdout(t, func() error { return emitExplainCheckJSON(report, "bundled-local") })

	// A sweep with misses must still fail, or a machine consumer reads a green exit off a red run.
	if err == nil {
		t.Error("a report with misses returned no error, so a caller cannot tell the gate failed")
	}

	var got explainCheckReport
	if jerr := json.Unmarshal([]byte(out), &got); jerr != nil {
		t.Fatalf("output is not valid JSON (%v); raw:\n%s", jerr, out)
	}
	if len(got.Misses) != 1 {
		t.Fatalf("misses = %d, want 1", len(got.Misses))
	}
	if got.Misses[0].Answer != longAnswer {
		t.Errorf("the answer was altered in transit; a truncated answer is what made the human report "+
			"unusable for diagnosis.\n got len %d\nwant len %d", len(got.Misses[0].Answer), len(longAnswer))
	}
	if !strings.Contains(got.Misses[0].Answer, "END_MARKER") {
		t.Error("the answer is truncated: the end marker is missing")
	}
	if got.Misses[0].Reason != "does not convey the purpose" {
		t.Errorf("verdict reason = %q", got.Misses[0].Reason)
	}
	// The denominator travels with the number. A coverage figure that arrives without its
	// denominator reads as full coverage, which is the reason Report keeps both.
	if got.Total != 489 || got.Asked != 2 {
		t.Errorf("total/asked = %d/%d, want 489/2", got.Total, got.Asked)
	}
	if got.Complete {
		t.Error("a 2-of-489 sample reported itself as complete")
	}
}

// A clean sweep must return no error, so the fix cannot be "always fail".
func TestEmitExplainCheckJSON_CleanSweepSucceeds(t *testing.T) {
	report := selfknowledge.Report{Total: 489, Asked: 489, Passed: 489}
	if _, err := captureStdout(t, func() error { return emitExplainCheckJSON(report, "bundled-local") }); err != nil {
		t.Errorf("a clean sweep returned an error: %v", err)
	}
}

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	// PrintJSON honours --quiet by printing nothing, which would make these assertions vacuous.
	viper.Set("quiet", false)
	viper.Set("json", true)
	t.Cleanup(func() { viper.Set("json", false) })

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	fnErr := fn()
	_ = w.Close()
	os.Stdout = orig

	b, _ := io.ReadAll(r)
	return string(b), fnErr
}
