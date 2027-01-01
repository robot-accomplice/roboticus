package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"roboticus/internal/db"
)

var subagentNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{1,63}$`)

// ComposeSubagentTool creates or updates a subagent through the authoritative
// runtime repository. It is orchestrator-only; subagents may not recursively
// compose new workers.
type ComposeSubagentTool struct{}

func (t *ComposeSubagentTool) Name() string { return "compose-subagent" }
func (t *ComposeSubagentTool) Description() string {
	return "Create or update a subagent on the live runtime path with model, role, skills, fallback models, an optional tool allow-list, and description."
}
func (t *ComposeSubagentTool) Risk() RiskLevel { return RiskDangerous }
func (t *ComposeSubagentTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"properties":{
			"name":{"type":"string","description":"Stable subagent name (letters, numbers, underscore, dash)"},
			"display_name":{"type":"string","description":"Human-friendly display name"},
			"model":{"type":"string","description":"Primary model for this subagent"},
			"role":{"type":"string","description":"Subagent role (default: subagent)"},
			"description":{"type":"string","description":"What this subagent is for"},
			"fixed_skills":{"type":"array","items":{"type":"string"},"description":"Pinned skills for this subagent"},
			"fallback_models":{"type":"array","items":{"type":"string"},"description":"Fallback models for this subagent"},
			"allowed_tools":{"type":"array","items":{"type":"string"},"description":"Tool names this subagent may use, and no others. Omit to leave every tool available. An empty list allows no tools. Every name must be a registered tool."},
			"enabled":{"type":"boolean","description":"Whether this subagent should be enabled immediately"}
		},
		"required":["name","model"]
	}`)
}

func (t *ComposeSubagentTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	if tctx.Store == nil {
		return nil, fmt.Errorf("database store not available")
	}
	var args struct {
		Name           string   `json:"name"`
		DisplayName    string   `json:"display_name"`
		Model          string   `json:"model"`
		Role           string   `json:"role"`
		Description    string   `json:"description"`
		FixedSkills    []string `json:"fixed_skills"`
		FallbackModels []string `json:"fallback_models"`
		AllowedTools   []string `json:"allowed_tools"` // nil (omitted) = unset, [] = set and empty
		Enabled        *bool    `json:"enabled"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid parameters: %w", err)
	}
	args.Name = strings.TrimSpace(args.Name)
	args.Model = strings.TrimSpace(args.Model)
	args.DisplayName = strings.TrimSpace(args.DisplayName)
	args.Role = strings.ToLower(strings.TrimSpace(args.Role))
	args.Description = strings.TrimSpace(args.Description)

	if args.Name == "" || args.Model == "" {
		return nil, fmt.Errorf("name and model are required")
	}
	if !subagentNamePattern.MatchString(args.Name) {
		return nil, fmt.Errorf("name must match %q", subagentNamePattern.String())
	}
	if args.Role == "" {
		args.Role = "subagent"
	}
	if args.Role == "orchestrator" {
		return nil, fmt.Errorf("compose-subagent may not create orchestrator roles")
	}

	isSubagent, err := db.IsSubagentName(ctx, tctx.Store, firstNonEmpty(tctx.AgentID, tctx.AgentName))
	if err != nil {
		return nil, err
	}
	if isSubagent {
		return nil, fmt.Errorf("subagents may not compose subagents directly")
	}

	// Same check as manifest load (db.ValidateAllowedTools). The names come from the live registry
	// through ListTools; when that hook is not wired the validator is nil and a set list fails
	// closed rather than going in unchecked.
	if err := db.ValidateAllowedTools(args.AllowedTools, registeredToolNameValidator(tctx)); err != nil {
		return nil, err
	}

	enabled := true
	if args.Enabled != nil {
		enabled = *args.Enabled
	}

	repo := db.NewSubagentCompositionRepository(tctx.Store)
	// WHY keep the stored list when the call omits allowed_tools: Upsert overwrites the column, so
	// an omitted field would turn a scoped subagent back into an all-tools one. Re-composing a
	// subagent must never widen its scope by accident; changing the scope takes an explicit list.
	if args.AllowedTools == nil {
		existing, err := repo.GetByName(ctx, args.Name)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			args.AllowedTools = existing.AllowedTools
		}
	}
	created, spec, err := repo.Upsert(ctx, db.SubagentSpec{
		Name:           args.Name,
		DisplayName:    args.DisplayName,
		Model:          args.Model,
		Role:           args.Role,
		Description:    args.Description,
		FixedSkills:    args.FixedSkills,
		FallbackModels: args.FallbackModels,
		AllowedTools:   args.AllowedTools,
		Enabled:        enabled,
	})
	if err != nil {
		return nil, err
	}

	data, _ := json.Marshal(map[string]any{
		"created":  created,
		"subagent": spec,
	})
	return &Result{Output: string(data)}, nil
}

// registeredToolNameValidator builds a name check from the live registry via tctx.ListTools. It
// returns nil when the hook is not wired, which db.ValidateAllowedTools treats as fail-closed.
func registeredToolNameValidator(tctx *Context) func(string) error {
	if tctx == nil || tctx.ListTools == nil {
		return nil
	}
	known := map[string]bool{}
	all, _ := tctx.ListTools("")
	for _, e := range all {
		known[e.Name] = true
	}
	return func(name string) error {
		if !known[name] {
			return errors.New("not a registered tool")
		}
		return nil
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
