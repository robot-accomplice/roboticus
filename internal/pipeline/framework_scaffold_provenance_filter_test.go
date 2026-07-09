package pipeline

import (
	"strings"
	"testing"
)

// These encode CC-2 intent: a model echo of the framework scaffold is caught by PROVENANCE
// (matching the actual injected content), including the reshaped/repositioned case the
// exact-prefix legacy filter misses, while genuine authored prose is preserved.

func TestStripScaffoldByProvenance_RejectsVerbatimEcho(t *testing.T) {
	scaffold := "[Active Memory] (recalled context — may be stale, verify before acting)\n" +
		"[Memory Index — call recall_memory(id) to load a memory]\n" +
		"- the operator prefers concise answers (recall: abc123)\n" +
		"- deployment uses blue-green cutover (recall: def456)"
	cleaned, isDump := stripScaffoldByProvenance(scaffold, []string{scaffold})
	if !isDump {
		t.Fatalf("a verbatim echo of the injected scaffold must be rejected as a dump; cleaned=%q", cleaned)
	}
}

func TestStripScaffoldByProvenance_StripsReshapedLeakPreservingAnswer(t *testing.T) {
	scaffold := "[Active Memory] (recalled context — may be stale, verify before acting)\n" +
		"- the operator prefers concise answers (recall: abc123)"
	// A genuine answer carrying one leaked scaffold line mid-body (reshaped, NOT a leading block
	// — exactly the case the exact-prefix filter misses).
	answer := "The capital of France is Paris.\n" +
		"- the operator prefers concise answers (recall: abc123)\n" +
		"Let me know if you need more detail."
	cleaned, isDump := stripScaffoldByProvenance(answer, []string{scaffold})
	if isDump {
		t.Fatalf("an authored answer with one stray scaffold line is not a dump")
	}
	if strings.Contains(cleaned, "recall: abc123") {
		t.Errorf("leaked scaffold line must be stripped; got %q", cleaned)
	}
	if !strings.Contains(cleaned, "The capital of France is Paris.") || !strings.Contains(cleaned, "need more detail") {
		t.Errorf("authored prose must be preserved; got %q", cleaned)
	}
}

func TestStripScaffoldByProvenance_NormalAnswerUntouched(t *testing.T) {
	scaffold := "[Active Memory] (recalled context — may be stale, verify before acting)\n" +
		"- the operator prefers concise answers (recall: abc123)"
	answer := "The capital of France is Paris. It has roughly two million residents."
	cleaned, isDump := stripScaffoldByProvenance(answer, []string{scaffold})
	if isDump || cleaned != answer {
		t.Errorf("a genuine answer with no scaffold lines must be untouched; isDump=%v cleaned=%q", isDump, cleaned)
	}
}

func TestStripScaffoldByProvenance_NoProvenanceNoOp(t *testing.T) {
	answer := "any authored answer at all"
	cleaned, isDump := stripScaffoldByProvenance(answer, nil)
	if isDump || cleaned != answer {
		t.Errorf("no injected scaffold => no-op; isDump=%v cleaned=%q", isDump, cleaned)
	}
}
