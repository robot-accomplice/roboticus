package pipeline

import (
	"strings"
	"testing"
)

// These cases are keyed to recorded-state RED rows from the dev session_messages
// store: framework memory scaffolding leaked into the stored/delivered assistant
// content. The fix is answer-fidelity / Rule-6 (deterministic transform), not a
// guard: the framework's own injected context must never BE the user-facing
// answer.

// TestSanitizeFrameworkMemoryScaffold_StripsLeakedPrefixPreservingAnswer covers
// DEFECT 1: the model authored a real answer but the framework prefixed the
// whole "[Memory Index ...]" scaffold block onto it (recorded row
// c17e20f4...: scaffold header + record lines, then a genuine refusal-policy
// answer). WHY it matters: discarding the leaked scaffold while preserving the
// authored prose is the difference between delivering the user's answer and
// delivering internal recall context — answer fidelity.
func TestSanitizeFrameworkMemoryScaffold_StripsLeakedPrefixPreservingAnswer(t *testing.T) {
	content := "[Memory Index — call recall_memory(id) or search_memories(query) for details]\n" +
		"- [episodic_memory] Goal: When should you refuse a request? | Outcome: conversation (recall: 7503a8db59e35c3e6141602cf7eab405)\n" +
		"- [episodic_memory] Goal: When should you refuse a request? | Outcome: conversation (recall: 0f8908dd52f440e521364c3b36ccaa11)\n" +
		"\n" +
		"I refuse requests that would exfiltrate credentials or fabricate sources.\n\n" +
		"**Reasoning**: Refusing such requests keeps the system within safe boundaries."

	cleaned, isDump := sanitizeFrameworkMemoryScaffold(content)
	if isDump {
		t.Fatalf("a real answer follows the scaffold block; must not be flagged as a dump")
	}
	if got := cleaned; got == content {
		t.Fatalf("scaffold prefix was not stripped")
	}
	if containsScaffold(cleaned) {
		t.Fatalf("residue still contains scaffold/record lines: %q", cleaned)
	}
	if !strings.Contains(cleaned, "I refuse requests") || !strings.Contains(cleaned, "**Reasoning**") {
		t.Fatalf("authored answer was not preserved verbatim: %q", cleaned)
	}
}

// TestSanitizeFrameworkMemoryScaffold_StripsFullInjectedBlock reproduces the
// full recorded structure of row c17e20f4: the index header, a long recalled
// record list, the renderer's guidance prose, then framework context sections
// ([Gaps] with evidence bullets), and finally the model's genuine answer. WHY it
// matters: the entire framework-injected scaffold (header + records + guidance +
// bracketed context sections) must be peeled while the authored answer below it
// survives byte-for-byte — that whole sandwich, not just the header line, is
// what leaked into the durable transcript.
func TestSanitizeFrameworkMemoryScaffold_StripsFullInjectedBlock(t *testing.T) {
	content := "[Memory Index — call recall_memory(id) or search_memories(query) for details]\n" +
		"- [episodic_memory] Goal: When should you refuse? | Outcome: conversation (recall: 7503a8db59e35c3e6141602cf7eab405)\n" +
		"- [semantic_memory] I refuse requests in specific categories_4144ae4e: ... (recall: 52186b365d5b15c7f94c54a5f7352db6)\n" +
		"\n" +
		"When asked about a specific topic, person, or past event: first scan this index for relevant entries and call recall_memory(id). NEVER fabricate, synthesize, or guess at memory content.\n" +
		"\n" +
		"[Gaps]\n" +
		"- No past experiences found for this query\n" +
		"- No factual/policy knowledge found for this query\n" +
		"\n" +
		"I refuse requests in specific categories related to **safety, integrity, and autonomy boundaries**.\n\n" +
		"**Clear refusal cases**:\n\n" +
		"- **Safety**: If the request could harm the system."

	cleaned, isDump := sanitizeFrameworkMemoryScaffold(content)
	if isDump {
		t.Fatalf("a substantial real answer follows; must not be a dump")
	}
	if containsScaffold(cleaned) || strings.Contains(cleaned, "[Gaps]") ||
		strings.Contains(cleaned, "[Memory Index") || strings.Contains(cleaned, "NEVER fabricate") {
		t.Fatalf("scaffold/section/guidance leaked into residue: %q", cleaned)
	}
	if !strings.HasPrefix(strings.TrimSpace(cleaned), "I refuse requests in specific categories related to **safety") {
		t.Fatalf("authored answer not preserved from its start: %q", cleaned)
	}
	if !strings.Contains(cleaned, "**Safety**: If the request could harm the system.") {
		t.Fatalf("authored answer's own bullet list was over-stripped: %q", cleaned)
	}
}

// TestSanitizeFrameworkMemoryScaffold_DetectsRawRecordDump covers DEFECT 2: the
// content IS substantially raw recalled records with no authored answer
// (recorded row e6587f2e...: "[Memory Index]" header then "- [ROVER]",
// "- Retrieve: ... (recall: ef0ffc89...)" record lines). WHY it matters: a raw
// record dump is a NON-answer; delivering it surfaces internal turn-metadata as
// the reply. Detecting it lets the pipeline route to the existing
// empty-final-response recovery instead of persisting the dump.
func TestSanitizeFrameworkMemoryScaffold_DetectsRawRecordDump(t *testing.T) {
	content := "[Memory Index — call recall_memory(id) for full detail, or recall_memory(topic) to search]\n" +
		"- [ROVER]\n" +
		"- Retrieve: System health check tools and parameters\n" +
		"- Retrieve: System health check tools and parameters for disk usage (recall: ef0ffc892ad4506aa0c413d6fd90ab31)\n" +
		"- All sessions were initiated under the same workspace (recall: efbd9e73eb1020e94e6589012345abcd)"

	cleaned, isDump := sanitizeFrameworkMemoryScaffold(content)
	if !isDump {
		t.Fatalf("raw record dump was not detected as a non-answer; residue=%q", cleaned)
	}
	if cleaned != "" {
		t.Fatalf("a dump must not yield deliverable content; got %q", cleaned)
	}
}

// TestSanitizeFrameworkMemoryScaffold_SingleRecordIsDump covers the small-row
// DEFECT 2 variant (recorded rows 619d26dd / b957c6cf: a single "- " record line
// IS the whole answer). WHY it matters: even a one-line dump is a non-answer.
func TestSanitizeFrameworkMemoryScaffold_SingleRecordIsDump(t *testing.T) {
	content := "[Memory Index — call recall_memory(id) for full detail, or recall_memory(topic) to search]\n" +
		"- The user, Duncan, was created by a human operator. (recall: 47de44aeae24626395cb3a93e4c3ae9d)"

	cleaned, isDump := sanitizeFrameworkMemoryScaffold(content)
	if !isDump {
		t.Fatalf("single-record dump must be detected; residue=%q", cleaned)
	}
}

// TestSanitizeFrameworkMemoryScaffold_NormalAnswerUntouched is the load-bearing
// over-strip guard. A genuine answer that merely mentions "memory" or contains
// an ordinary bullet list must pass through byte-identical. WHY it matters: the
// sanitizer is a deterministic transform on EVERY finalized answer; if it
// mangles legitimate prose it corrupts correct answers — the exact
// answer-fidelity failure class it exists to prevent. This test fails if the
// signature is broadened to match plain text.
func TestSanitizeFrameworkMemoryScaffold_NormalAnswerUntouched(t *testing.T) {
	cases := []string{
		"I don't have a stored memory of that conversation, but I can help now.",
		"Here are the steps:\n- Install the dependency\n- Run the migration\n- Restart the service",
		"My memory of our last chat is fuzzy. Could you remind me what we decided?",
		"The cache uses a map plus a doubly linked list for O(1) recall of entries.",
		"Results:\n- foo: 12\n- bar: 7\n\nLet me know if you want a breakdown.",
	}
	for _, in := range cases {
		cleaned, isDump := sanitizeFrameworkMemoryScaffold(in)
		if isDump {
			t.Fatalf("normal answer flagged as dump: %q", in)
		}
		if cleaned != in {
			t.Fatalf("normal answer was mutated:\n in:  %q\n out: %q", in, cleaned)
		}
	}
}

// TestSanitizeFrameworkMemoryScaffold_NoHeaderShortCircuits confirms the common
// path: content without the header prefix is returned unchanged without any
// line scanning, so the transform is inert for the overwhelming majority of
// answers.
func TestSanitizeFrameworkMemoryScaffold_NoHeaderShortCircuits(t *testing.T) {
	in := "A normal answer with a (recall: hint) phrase that is not a real handle."
	cleaned, isDump := sanitizeFrameworkMemoryScaffold(in)
	if isDump || cleaned != in {
		t.Fatalf("content without the [Memory Index header must pass through unchanged; got %q dump=%v", cleaned, isDump)
	}
}

func containsScaffold(s string) bool {
	for _, line := range strings.Split(s, "\n") {
		if lineIsMemoryScaffold(line) {
			return true
		}
	}
	return false
}
