// Code organization: test file split by responsibility (~500-line cap).
package tools

import (
	"context"
	"encoding/json"
	"roboticus/internal/testutil"
	"strings"
	"testing"
)

// verboseDescription mimics a budget-blowing skill description (e.g.
// rust-cli-tools): a full multi-sentence prose blob that, when emitted for
// every skill, inflates the agent prompt beyond the token budget.
const verboseDescription = "Build production-grade Rust command-line tools. " +
	"Covers argument parsing with clap, structured logging, error handling " +
	"with anyhow and thiserror, configuration files, subcommands, shell " +
	"completion generation, and packaging for distribution across platforms."

// TestAvailableSkillsTool_TerseIndexNoFullDescriptions encodes WHY the default
// listing must stay terse: the full per-skill description blows the agent
// prompt budget (F16). The index must carry only id + a short brief, never the
// full verbose description text.
func TestAvailableSkillsTool_TerseIndexNoFullDescriptions(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO skills
		    (id, name, kind, description, source_path, content_hash, triggers_json, tool_chain_json, enabled, risk_level, version, author, registry_source, usage_count, last_used_at)
		  VALUES
		    ('sk-1', 'rust-cli-tools', 'structured', ?, '/tmp/rust.md', 'abc123',
		     '["rust","cli"]', '["bash"]', 1, 'Caution', '1.2.3', 'local', 'local', 7, '2026-04-20T12:00:00Z')`,
		verboseDescription); err != nil {
		t.Fatalf("insert skill: %v", err)
	}

	tool := &AvailableSkillsTool{}
	result, err := tool.Execute(context.Background(), `{}`, &Context{Store: store})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	// The full verbose description must NOT appear anywhere in the index
	// output: that is the whole point of the terse index (prompt-budget).
	if strings.Contains(result.Output, verboseDescription) {
		t.Fatalf("terse index leaked full description; output blows prompt budget:\n%s", result.Output)
	}

	var out struct {
		Skills []struct {
			ID    string `json:"id"`
			Brief string `json:"brief"`
		} `json:"skills"`
		Count int `json:"count"`
	}
	if err := json.Unmarshal([]byte(result.Output), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.Count != 1 || len(out.Skills) != 1 {
		t.Fatalf("expected one skill, got %+v", out)
	}
	if out.Skills[0].ID != "rust-cli-tools" {
		t.Fatalf("expected skill id, got %q", out.Skills[0].ID)
	}
	brief := out.Skills[0].Brief
	if brief == "" {
		t.Fatalf("expected a non-empty brief")
	}
	// A brief is a 3-7 word clause derived from the description, never the
	// whole prose blob.
	if words := len(strings.Fields(brief)); words > 7 {
		t.Fatalf("brief is not terse (%d words > 7): %q", words, brief)
	}
}

// TestAvailableSkillsTool_LazyDetailForNamedSkill encodes WHY lazy activation
// exists: the model must be able to pull the FULL description for a single
// named skill on demand, without the index paying that token cost for every
// skill up front.
func TestAvailableSkillsTool_LazyDetailForNamedSkill(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO skills
		    (id, name, kind, description, source_path, content_hash, triggers_json, tool_chain_json, enabled, risk_level, version, author, registry_source, usage_count, last_used_at)
		  VALUES
		    ('sk-1', 'rust-cli-tools', 'structured', ?, '/tmp/rust.md', 'abc123',
		     '["rust","cli"]', '["bash"]', 1, 'Caution', '1.2.3', 'local', 'local', 7, '2026-04-20T12:00:00Z')`,
		verboseDescription); err != nil {
		t.Fatalf("insert skill: %v", err)
	}

	tool := &AvailableSkillsTool{}
	result, err := tool.Execute(context.Background(), `{"skill":"rust-cli-tools"}`, &Context{Store: store})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	// Lazy activation: the full description IS retrievable for the named skill.
	if !strings.Contains(result.Output, verboseDescription) {
		t.Fatalf("lazy detail did not return full description:\n%s", result.Output)
	}

	var detail struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Triggers    []string `json:"triggers"`
		ToolChain   []string `json:"tool_chain"`
	}
	if err := json.Unmarshal([]byte(result.Output), &detail); err != nil {
		t.Fatalf("unmarshal detail: %v", err)
	}
	if detail.Name != "rust-cli-tools" {
		t.Fatalf("expected named skill detail, got %q", detail.Name)
	}
	if detail.Description != verboseDescription {
		t.Fatalf("expected full description in detail, got %q", detail.Description)
	}
	if len(detail.Triggers) != 2 || len(detail.ToolChain) != 1 {
		t.Fatalf("expected parsed trigger/tool arrays in detail, got %+v", detail)
	}
}

// TestAvailableSkillsTool_LazyDetailRecordsActivationUsage encodes WHY activation
// must credit usage: pulling a skill's full detail by name is how the agent
// ACTIVATES it to follow it (the dominant path for instruction/knowledge skills).
// If activation records nothing, last_used_at stays stale and the mechanic
// false-flags actively-used skills as never-used detritus (field-confirmed bug).
func TestAvailableSkillsTool_LazyDetailRecordsActivationUsage(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO skills
		    (id, name, kind, description, source_path, content_hash, triggers_json, tool_chain_json, enabled, risk_level, version, author, registry_source, usage_count, last_used_at)
		  VALUES
		    ('sk-1', 'rust-cli-tools', 'structured', ?, '/tmp/rust.md', 'abc123',
		     '["rust","cli"]', '["bash"]', 1, 'Caution', '1.2.3', 'local', 'local', 7, '2026-04-20T12:00:00Z')`,
		verboseDescription); err != nil {
		t.Fatalf("insert skill: %v", err)
	}

	tool := &AvailableSkillsTool{}
	if _, err := tool.Execute(context.Background(), `{"skill":"rust-cli-tools"}`, &Context{Store: store}); err != nil {
		t.Fatalf("execute: %v", err)
	}

	var count int
	var lastUsed string
	if err := store.QueryRowContext(context.Background(),
		`SELECT usage_count, COALESCE(last_used_at, '') FROM skills WHERE name = 'rust-cli-tools'`).
		Scan(&count, &lastUsed); err != nil {
		t.Fatalf("query usage: %v", err)
	}
	if count != 8 {
		t.Fatalf("activation did not increment usage_count: got %d, want 8", count)
	}
	if strings.HasPrefix(lastUsed, "2026-04-20") || lastUsed == "" {
		t.Fatalf("activation did not refresh last_used_at (still %q); activating a skill to follow it must count as use", lastUsed)
	}
}

// TestAvailableSkillsTool_LazyDetailUnknownSkill fails loud (Rule 12) when the
// model requests detail for a skill that does not exist.
func TestAvailableSkillsTool_LazyDetailUnknownSkill(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &AvailableSkillsTool{}
	result, err := tool.Execute(context.Background(), `{"skill":"does-not-exist"}`, &Context{Store: store})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(strings.ToLower(result.Output), "not found") {
		t.Fatalf("expected a not-found signal for unknown skill, got %q", result.Output)
	}
}
