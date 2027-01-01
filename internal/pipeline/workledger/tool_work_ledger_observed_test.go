// Code organization: part of package pipeline, split by responsibility (~500-line cap).

package workledger

import (
	"strings"
	"testing"

	"roboticus/internal/db"
)

// RECORDED (suite at c914f0db, long_mixed_topic_continuity, session e9e6bcb9). The final question
// asks which docs facts interrupted the session ~18 turns earlier. By then the turn holding the
// roadmap search had left the history window, and the ledger said only
// "glob_files(path=.../docs) -> done": no pattern, no result. The facts were gone from the prompt.
// In 10 recorded final requests across runs the roadmap names were in context once, and that is
// the only answer that named them. The outputs below are the exact recorded tool outputs.
var recordedEnumerations = []db.ToolWorkRow{
	{ToolName: "glob_files", Status: "success",
		Input:  `{"path":"/Users/operator/code/outrider/kopos-engine/docs","pattern":"**/*.md"}`,
		Output: "count=173"},
	{ToolName: "glob_files", Status: "success",
		Input:  `{"pattern": "**/*roadmap*", "limit": 10, "path": "/Users/operator/code/outrider/kopos-engine/docs"}`,
		Output: "../../../../../code/outrider/kopos-engine/docs/architext/data/roadmap.json\n../../../../../code/outrider/kopos-engine/docs/parity-forensics/v1.0.7-roadmap.md"},
	{ToolName: "glob_files", Status: "success",
		Input:  `{"path":"/Users/operator/code/outrider/kopos-engine/docs","pattern":"**/*architecture*.md"}`,
		Output: "architecture docs under /Users/operator/code/outrider/kopos-engine/docs:\n/Users/operator/code/outrider/kopos-engine/docs/architecture-rules-diagrams.md\n/Users/operator/code/outrider/kopos-engine/docs/memory-architecture-spec.md"},
	{ToolName: "list_directory", Status: "success",
		Input:  `{"path": "/Users/operator/code/outrider/kopos-engine"}`,
		Output: ".DS_Store (6148 bytes)\n.claude/\n.codex/\n.git/\nAGENTS.md (13485 bytes)\nARCHITECTURE.md (19061 bytes)\nCHANGELOG.md (135867 bytes)\ncmd/\ndocs/\ninternal/\nscripts/"},
}

// What an enumeration FOUND survives in the ledger, so a fact the agent observed is still in the
// prompt after its turn leaves the history window.
func TestToolWorkLedger_StatesWhatEnumerationsFound(t *testing.T) {
	ledger := Build(recordedEnumerations)
	for _, want := range []string{
		"pattern=**/*roadmap*", "roadmap.json", "v1.0.7-roadmap.md", // the facts the final question needs
		"count=173",
		"architecture-rules-diagrams.md", "memory-architecture-spec.md",
		"AGENTS.md", "docs/",
	} {
		if !strings.Contains(ledger, want) {
			t.Errorf("ledger lacks %q:\n%s", want, ledger)
		}
	}
	if strings.Contains(ledger, "architecture docs under") || strings.Contains(ledger, "6148 bytes") {
		t.Errorf("headers and sizes are noise, not findings:\n%s", ledger)
	}
}

// The ledger is in every prompt; a large listing must not crowd out the turn.
func TestToolWorkLedger_ObservedListIsBounded(t *testing.T) {
	var lines []string
	for i := 0; i < 500; i++ {
		lines = append(lines, "/repo/docs/file-number-"+strings.Repeat("x", i%7)+".md")
	}
	ledger := Build([]db.ToolWorkRow{{ToolName: "glob_files", Status: "success",
		Input: `{"path":"/repo/docs","pattern":"**/*.md"}`, Output: strings.Join(lines, "\n")}})
	line := ledger[strings.Index(ledger, "1. "):]
	if len(line) > maxLedgerTargetChars+maxLedgerObservedChars+40 {
		t.Errorf("observed list not bounded (%d chars):\n%s", len(line), line)
	}
	if !strings.Contains(line, "more") {
		t.Errorf("a truncated list must say how many it left out:\n%s", line)
	}
}

// Only read-only enumerations report what they found. Any other tool's output can carry file
// bodies, message contents or credentials, and stays out of the prompt as before.
func TestToolWorkLedger_OtherToolsReportNoOutput(t *testing.T) {
	ledger := Build([]db.ToolWorkRow{
		{ToolName: "read_file", Status: "success", Input: `{"path":"/repo/.env"}`, Output: "API_KEY=sk-live-secret"},
		{ToolName: "bash", Status: "success", Input: `{"command":"cat ~/.ssh/id_rsa"}`, Output: "-----BEGIN PRIVATE KEY-----"},
	})
	for _, leak := range []string{"sk-live-secret", "PRIVATE KEY"} {
		if strings.Contains(ledger, leak) {
			t.Errorf("non-enumeration output leaked %q:\n%s", leak, ledger)
		}
	}
}

// A failed enumeration found nothing; the ledger keeps saying FAILED and adds no findings.
func TestToolWorkLedger_FailedEnumerationReportsNoFindings(t *testing.T) {
	ledger := Build([]db.ToolWorkRow{{ToolName: "glob_files", Status: "error",
		Input: `{"path":"/repo/docs"}`, Output: "error: invalid glob pattern: pattern is required"}})
	if !strings.Contains(ledger, "FAILED") || strings.Contains(ledger, "invalid glob pattern") {
		t.Errorf("failed enumeration:\n%s", ledger)
	}
}

// A count taken from the head of a long output is a minimum, and the ledger says so.
func TestToolWorkLedger_TruncatedOutputCountIsAMinimum(t *testing.T) {
	ledger := Build([]db.ToolWorkRow{{ToolName: "list_directory", Status: "success",
		Input: `{"path":"/repo"}`, Output: "a.md\nb.md\nc.md", OutputTruncated: true}})
	if !strings.Contains(ledger, "found at least 3") {
		t.Errorf("a truncated listing must not state an exact count:\n%s", ledger)
	}
}

// RECORDED (suite at 19fcf9cb, session bd2d2ea1): a glob with a limit begins its output with
// "matched at least 50 files; showing first 50 due to limit". That line is the tool's own note that
// the list is incomplete, not a file name; it was rendered as one.
func TestToolWorkLedger_LimitHeaderIsNotAFindingAndMakesTheCountAMinimum(t *testing.T) {
	ledger := Build([]db.ToolWorkRow{{ToolName: "glob_files", Status: "success",
		Input:  `{"pattern": "**/*.md", "limit": 50, "path": "/Users/operator/code/outrider/kopos-engine/docs"}`,
		Output: "matched at least 50 files; showing first 50 due to limit\n../../../../../code/outrider/kopos-engine/docs/CONFIG.md\n../../../../../code/outrider/kopos-engine/docs/README.md"}})
	if strings.Contains(ledger, "matched at least") {
		t.Errorf("the limit header was rendered as a finding:\n%s", ledger)
	}
	if !strings.Contains(ledger, "found at least 2: CONFIG.md, README.md") {
		t.Errorf("a limited listing must state a minimum count:\n%s", ledger)
	}
}

// Every recorded enumeration with a result is a finding, so the findings note can name it.
func TestFindings_EveryEnumerationWithAResult(t *testing.T) {
	if findings := Findings(recordedEnumerations); len(findings) != 4 {
		t.Fatalf("findings = %d, want 4 (every enumeration with a result): %q", len(findings), findings)
	}
}
