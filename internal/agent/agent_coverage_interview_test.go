// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"strings"
	"testing"
)

func TestNewInterviewState(t *testing.T) {
	s := NewInterviewState("sess-1")
	if s.SessionID != "sess-1" {
		t.Errorf("SessionID = %q, want %q", s.SessionID, "sess-1")
	}
	if s.StartedAt.IsZero() {
		t.Error("StartedAt should be set")
	}
	if s.Coverage() != 0 {
		t.Errorf("fresh state should have 0 coverage, got %d", s.Coverage())
	}
	if s.CanGenerate() {
		t.Error("fresh state should not be able to generate")
	}
}

func TestInterviewState_AddTurnAndCoverage(t *testing.T) {
	s := NewInterviewState("sess-2")

	categories := []InterviewCategory{
		CatIdentity, CatCommunication, CatProactiveness, CatDomain, CatBoundaries,
	}
	for i, cat := range categories {
		s.AddTurn(cat, "Q"+string(rune('0'+i)), "A"+string(rune('0'+i)))
	}

	if got := s.Coverage(); got != 5 {
		t.Errorf("Coverage() = %d, want 5", got)
	}
	if !s.CanGenerate() {
		t.Error("should be able to generate after 5 categories")
	}
	if len(s.Turns) != 5 {
		t.Errorf("Turns count = %d, want 5", len(s.Turns))
	}
}

func TestInterviewState_DuplicateCategory(t *testing.T) {
	s := NewInterviewState("sess-3")
	s.AddTurn(CatIdentity, "Q1", "A1")
	s.AddTurn(CatIdentity, "Q2", "A2") // same category again
	if s.Coverage() != 1 {
		t.Errorf("duplicate category should still count as 1, got %d", s.Coverage())
	}
	if len(s.Turns) != 2 {
		t.Errorf("should have 2 turns even with duplicate category, got %d", len(s.Turns))
	}
}

func TestBuildInterviewPrompt(t *testing.T) {
	prompt := BuildInterviewPrompt()
	if prompt == "" {
		t.Error("interview prompt should not be empty")
	}
	if len(prompt) < 100 {
		t.Errorf("interview prompt suspiciously short: %d chars", len(prompt))
	}
	if !strings.Contains(prompt, "first explicit interview question must always be the agent's name") {
		t.Error("interview prompt should require asking for the agent name first")
	}
	if !strings.Contains(prompt, "infer the likely behavioral traits associated with it") {
		t.Error("interview prompt should seed the interview from a reference identity")
	}
}

func TestGeneratePersonalityTOML(t *testing.T) {
	s := NewInterviewState("sess-4")
	s.AddTurn(CatIdentity, "What name?", "Call me Hal")
	s.AddTurn(CatBoundaries, "Any limits?", "No spending over $100")
	s.AddTurn(CatOperator, "Who are you?", "I'm an engineer")
	s.AddTurn(CatCommunication, "Style?", "Keep it brief")
	s.AddTurn(CatGoals, "Goals?", "Ship faster")
	s.AddTurn(CatIntegrations, "Platforms?", "Slack and GitHub")

	result := GeneratePersonalityTOML(s)

	expectedFiles := []string{"OS.toml", "FIRMWARE.toml", "OPERATOR.toml", "DIRECTIVES.toml"}
	for _, f := range expectedFiles {
		content, ok := result[f]
		if !ok {
			t.Errorf("missing file %q in result", f)
			continue
		}
		if content == "" {
			t.Errorf("%q is empty", f)
		}
	}

	// Verify identity answers are referenced in OS.toml.
	if os := result["OS.toml"]; os != "" {
		if !strContains(os, "Hal") {
			t.Error("OS.toml should reference interview identity answer")
		}
	}

	// Verify boundary rules in FIRMWARE.toml.
	if fw := result["FIRMWARE.toml"]; fw != "" {
		if !strContains(fw, "No spending over $100") {
			t.Error("FIRMWARE.toml should include boundary answer")
		}
	}

	// Verify goals in DIRECTIVES.toml.
	if dir := result["DIRECTIVES.toml"]; dir != "" {
		if !strContains(dir, "Ship faster") {
			t.Error("DIRECTIVES.toml should include goal")
		}
	}
}

func TestGeneratePersonalityTOML_EmptyState(t *testing.T) {
	s := NewInterviewState("sess-empty")
	result := GeneratePersonalityTOML(s)
	// Should produce all 4 files even with no answers.
	if len(result) != 4 {
		t.Errorf("expected 4 files, got %d", len(result))
	}
}

// ---------------------------------------------------------------------------
// Obsidian tests (all at 0%)
// ---------------------------------------------------------------------------

// KOP-391: the enforced spend and risk gates live in kopos.toml [approvals]. A FIRMWARE.toml
// [approvals] table looks enforced and is not, so the interview must not write one.
func TestGeneratePersonalityTOML_FirmwareHasNoApprovals(t *testing.T) {
	s := NewInterviewState("s1")
	s.AddTurn(CatBoundaries, "Limits?", "never email my boss")
	fw := GeneratePersonalityTOML(s)["FIRMWARE.toml"]
	if strings.Contains(fw, "[approvals]") || strings.Contains(fw, "spending_threshold") {
		t.Fatalf("FIRMWARE.toml still carries approvals:\n%s", fw)
	}
	if !strings.Contains(fw, "never email my boss") {
		t.Fatalf("boundary rule lost:\n%s", fw)
	}
}
