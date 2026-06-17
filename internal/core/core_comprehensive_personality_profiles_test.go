// Code organization: test file split by responsibility (~500-line cap).

package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// personality_loader.go
// ---------------------------------------------------------------------------

func TestLoadOsConfig_DefaultOnMissing(t *testing.T) {
	dir := t.TempDir()
	cfg, err := LoadOsConfig(dir, "")
	if err != nil {
		t.Fatalf("missing file should return defaults: %v", err)
	}
	if cfg.Identity.Name != "roboticus" {
		t.Errorf("default name = %q, want roboticus", cfg.Identity.Name)
	}
	if cfg.Voice.Formality != "balanced" {
		t.Errorf("default formality = %q, want balanced", cfg.Voice.Formality)
	}
}

func TestLoadOsConfig_CustomFilename(t *testing.T) {
	dir := t.TempDir()
	content := `
[identity]
name = "custom-bot"
version = "2.0"

[voice]
formality = "formal"
`
	if err := os.WriteFile(filepath.Join(dir, "custom.toml"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadOsConfig(dir, "custom.toml")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if cfg.Identity.Name != "custom-bot" {
		t.Errorf("name = %q, want custom-bot", cfg.Identity.Name)
	}
	if cfg.Identity.Version != "2.0" {
		t.Errorf("version = %q, want 2.0", cfg.Identity.Version)
	}
}

func TestLoadOsConfig_InvalidTOML(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "OS.toml"), []byte("{{bad"), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := LoadOsConfig(dir, "")
	if err == nil {
		t.Error("invalid TOML should return error")
	}
}

func TestLoadFirmwareConfig_DefaultOnMissing(t *testing.T) {
	dir := t.TempDir()
	cfg, err := LoadFirmwareConfig(dir, "")
	if err != nil {
		t.Fatalf("missing file should return defaults: %v", err)
	}
	if cfg.Approvals.SpendingThreshold != 50.0 {
		t.Errorf("default spending_threshold = %f, want 50.0", cfg.Approvals.SpendingThreshold)
	}
}

func TestLoadFirmwareConfig_CustomFile(t *testing.T) {
	dir := t.TempDir()

	// Use MarshalTOML-compatible keys by round-tripping.
	fw := FirmwareConfig{
		Approvals: FirmwareApprovals{
			SpendingThreshold:   100.0,
			RequireConfirmation: "always",
		},
		Rules: []FirmwareRule{
			{RuleType: "must", Rule: "be helpful"},
			{RuleType: "must_not", Rule: "be rude"},
		},
	}
	data, err := tomlMarshal(fw)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "FIRMWARE.toml"), data, 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadFirmwareConfig(dir, "")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if cfg.Approvals.SpendingThreshold != 100.0 {
		t.Errorf("spending_threshold = %f, want 100.0", cfg.Approvals.SpendingThreshold)
	}
	if len(cfg.Rules) != 2 {
		t.Fatalf("rules count = %d, want 2", len(cfg.Rules))
	}
}

func TestLoadFirmwareConfig_InvalidTOML(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "FIRMWARE.toml"), []byte("{{bad"), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := LoadFirmwareConfig(dir, "")
	if err == nil {
		t.Error("invalid TOML should return error")
	}
}

func TestFormatFirmwareRules(t *testing.T) {
	// Empty rules.
	fw := FirmwareConfig{}
	if result := FormatFirmwareRules(fw); result != "" {
		t.Errorf("empty rules should return empty string, got %q", result)
	}

	// With rules.
	fw.Rules = []FirmwareRule{
		{RuleType: "must", Rule: "be helpful"},
		{RuleType: "must_not", Rule: "be rude"},
		{RuleType: "custom", Rule: "custom rule"},
	}
	result := FormatFirmwareRules(fw)
	if !strings.Contains(result, "MUST: be helpful") {
		t.Errorf("should contain MUST rule, got %q", result)
	}
	if !strings.Contains(result, "MUST NOT: be rude") {
		t.Errorf("should contain MUST NOT rule, got %q", result)
	}
	if !strings.Contains(result, "- custom rule") {
		t.Errorf("should contain custom rule, got %q", result)
	}
}

func TestFormatOsPersonality(t *testing.T) {
	// With prompt_text set, should return it directly.
	os1 := OsConfig{PromptText: "I am a helpful bot."}
	if result := FormatOsPersonality(os1); result != "I am a helpful bot." {
		t.Errorf("should return prompt_text, got %q", result)
	}

	// Without prompt_text, should generate from voice params.
	os2 := OsConfig{
		Voice: OsVoice{
			Formality: "balanced",
			Verbosity: "concise",
			Humor:     "dry",
		},
	}
	result := FormatOsPersonality(os2)
	if !strings.Contains(result, "Formality: balanced") {
		t.Errorf("should contain formality, got %q", result)
	}
	if !strings.Contains(result, "Verbosity: concise") {
		t.Errorf("should contain verbosity, got %q", result)
	}
	if !strings.HasSuffix(result, ".") {
		t.Errorf("should end with period, got %q", result)
	}

	// Empty voice params.
	os3 := OsConfig{}
	if result := FormatOsPersonality(os3); result != "" {
		t.Errorf("empty voice should return empty string, got %q", result)
	}
}

// ---------------------------------------------------------------------------
// profiles.go — additional coverage
// ---------------------------------------------------------------------------

func TestProfileRegistry_SwitchNonexistent(t *testing.T) {
	reg := NewProfileRegistry(t.TempDir())
	err := reg.Switch("nonexistent")
	if err == nil {
		t.Error("switching to nonexistent profile should fail")
	}
}

func TestProfileRegistry_DeleteNonexistent(t *testing.T) {
	reg := NewProfileRegistry(t.TempDir())
	err := reg.Delete("nonexistent")
	if err == nil {
		t.Error("deleting nonexistent profile should fail")
	}
}

func TestProfileRegistry_CreateEmptyName(t *testing.T) {
	reg := NewProfileRegistry(t.TempDir())
	_, err := reg.Create("", "desc")
	if err == nil {
		t.Error("empty profile name should fail")
	}
}

func TestProfileRegistry_ConfigDir(t *testing.T) {
	base := t.TempDir()
	reg := NewProfileRegistry(base)

	// Default profile returns base path.
	dir := reg.ConfigDir("default")
	if dir != base {
		t.Errorf("default config dir = %q, want %q", dir, base)
	}

	// Nonexistent profile returns base path.
	dir = reg.ConfigDir("nonexistent")
	if dir != base {
		t.Errorf("nonexistent config dir = %q, want %q", dir, base)
	}

	// Created profile returns profile-specific path.
	_, err := reg.Create("myprofile", "test")
	if err != nil {
		t.Fatal(err)
	}
	dir = reg.ConfigDir("myprofile")
	expected := filepath.Join(base, "profiles", "myprofile")
	if dir != expected {
		t.Errorf("profile config dir = %q, want %q", dir, expected)
	}
}

func TestProfileRegistry_ActiveFallsBackToDefault(t *testing.T) {
	base := t.TempDir()
	reg := NewProfileRegistry(base)
	// Manually deactivate default (edge case).
	reg.profiles["default"].Active = false

	active := reg.Active()
	if active.Name != "Default" {
		t.Errorf("should fall back to default, got %q", active.Name)
	}
}

// ---------------------------------------------------------------------------
// personality.go — DefaultOsConfig, DefaultFirmwareConfig
// ---------------------------------------------------------------------------

func TestDefaultOsConfig(t *testing.T) {
	cfg := DefaultOsConfig()
	if cfg.Identity.Name != "roboticus" {
		t.Errorf("default os name = %q", cfg.Identity.Name)
	}
	if cfg.Voice.Domain != "general" {
		t.Errorf("default voice domain = %q", cfg.Voice.Domain)
	}
}

func TestDefaultFirmwareConfig(t *testing.T) {
	cfg := DefaultFirmwareConfig()
	if cfg.Approvals.SpendingThreshold != 50.0 {
		t.Errorf("default spending threshold = %f", cfg.Approvals.SpendingThreshold)
	}
	if cfg.Approvals.RequireConfirmation != "risky" {
		t.Errorf("default require_confirmation = %q", cfg.Approvals.RequireConfirmation)
	}
	if len(cfg.Rules) == 0 {
		t.Fatal("default firmware should include an immutable user-agent contract")
	}
	rendered := FormatFirmwareRules(cfg)
	if !strings.Contains(rendered, "MUST: Preserve user trust") {
		t.Fatalf("default firmware missing trust-preservation rule: %q", rendered)
	}
	if strings.Count(rendered, "\n") > 8 {
		t.Fatalf("default firmware should stay compact, got %d lines: %q", strings.Count(rendered, "\n"), rendered)
	}
}
