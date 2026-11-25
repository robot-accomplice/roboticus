package db

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestSubagentCompositionRepository_UpsertCreateAndUpdate(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()
	repo := NewSubagentCompositionRepository(store)

	created, spec, err := repo.Upsert(ctx, SubagentSpec{
		Name:           "researcher",
		DisplayName:    "Researcher",
		Model:          "ollama/phi4-mini:latest",
		Role:           "subagent",
		Description:    "Finds evidence",
		FixedSkills:    []string{"search", "summarize"},
		FallbackModels: []string{"moonshot/kimi-k2-turbo-preview"},
		Enabled:        true,
	})
	if err != nil {
		t.Fatalf("Upsert create: %v", err)
	}
	if !created || spec == nil || spec.ID == "" {
		t.Fatalf("unexpected create result: created=%v spec=%+v", created, spec)
	}

	created, spec, err = repo.Upsert(ctx, SubagentSpec{
		Name:           "researcher",
		DisplayName:    "Research Lead",
		Model:          "moonshot/kimi-k2-turbo-preview",
		Role:           "subagent",
		Description:    "Updated",
		FixedSkills:    []string{"search"},
		FallbackModels: []string{"ollama/phi4-mini:latest"},
		Enabled:        false,
	})
	if err != nil {
		t.Fatalf("Upsert update: %v", err)
	}
	if created {
		t.Fatal("expected update to return created=false")
	}
	if spec == nil || spec.DisplayName != "Research Lead" || spec.Model != "moonshot/kimi-k2-turbo-preview" || spec.Enabled {
		t.Fatalf("unexpected updated spec: %+v", spec)
	}
}

// allowed_tools_json is NULL for unset (every tool) and '[]' for set-but-empty (no tool). The two
// must round-trip distinguishably or an empty scope would silently widen to all tools.
func TestSubagentCompositionRepository_AllowedToolsRoundTrip(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()
	repo := NewSubagentCompositionRepository(store)

	cases := []struct {
		name string
		in   []string
	}{
		{"unset", nil},
		{"empty", []string{}},
		{"populated", []string{"read_file", "mail_send"}},
	}
	for _, c := range cases {
		if _, _, err := repo.Upsert(ctx, SubagentSpec{Name: c.name, Model: "m", Role: "subagent", Enabled: true, AllowedTools: c.in}); err != nil {
			t.Fatalf("%s: Upsert: %v", c.name, err)
		}
		got, err := repo.GetByName(ctx, c.name)
		if err != nil || got == nil {
			t.Fatalf("%s: GetByName: %v %v", c.name, got, err)
		}
		if (c.in == nil) != (got.AllowedTools == nil) {
			t.Errorf("%s: nil-ness changed: in=%#v got=%#v", c.name, c.in, got.AllowedTools)
		}
		if len(got.AllowedTools) != len(c.in) {
			t.Errorf("%s: got %v, want %v", c.name, got.AllowedTools, c.in)
		}
		for i := range c.in {
			if got.AllowedTools[i] != c.in[i] {
				t.Errorf("%s: got %v, want %v", c.name, got.AllowedTools, c.in)
			}
		}
	}

	// Re-upserting with nil clears a previously stored list (the manifest is the source of truth).
	if _, _, err := repo.Upsert(ctx, SubagentSpec{Name: "populated", Model: "m", Role: "subagent", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	got, _ := repo.GetByName(ctx, "populated")
	if got.AllowedTools != nil {
		t.Errorf("re-upsert with nil left %v; want unset", got.AllowedTools)
	}
}

func TestValidateAllowedTools(t *testing.T) {
	ok := func(string) error { return nil }
	bad := func(string) error { return errors.New("nope") }
	if err := ValidateAllowedTools(nil, nil); err != nil {
		t.Errorf("unset list must pass even with no validator: %v", err)
	}
	if err := ValidateAllowedTools([]string{"a"}, nil); !errors.Is(err, ErrNoToolNameValidator) {
		t.Errorf("err = %v, want ErrNoToolNameValidator", err)
	}
	if err := ValidateAllowedTools([]string{"a"}, ok); err != nil {
		t.Errorf("known name rejected: %v", err)
	}
	if err := ValidateAllowedTools([]string{"a"}, bad); err == nil || !strings.Contains(err.Error(), `"a"`) {
		t.Errorf("err = %v, want unknown-tool error naming a", err)
	}
	if err := ValidateAllowedTools([]string{" "}, ok); err == nil {
		t.Error("blank tool name must be rejected")
	}
}
