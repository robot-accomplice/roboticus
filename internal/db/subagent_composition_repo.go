package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

type SubagentSpec struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	DisplayName    string   `json:"display_name,omitempty"`
	Model          string   `json:"model"`
	Role           string   `json:"role"`
	Description    string   `json:"description,omitempty"`
	FixedSkills    []string `json:"fixed_skills,omitempty"`
	FallbackModels []string `json:"fallback_models,omitempty"`
	// AllowedTools is the tool-name allow-list (KOP-325). Unlike FixedSkills and FallbackModels,
	// nil and empty MEAN DIFFERENT THINGS here: nil = unset = every tool is available (the
	// behaviour before this field existed); a non-nil empty slice = set but empty = no tool is
	// allowed. There is no omitempty: a set-but-empty list must survive JSON encoding as [].
	AllowedTools []string `json:"allowed_tools"`
	Enabled      bool     `json:"enabled"`
}

type SubagentCompositionRepository struct {
	q Querier
}

func NewSubagentCompositionRepository(q Querier) *SubagentCompositionRepository {
	return &SubagentCompositionRepository{q: q}
}

func (r *SubagentCompositionRepository) GetByName(ctx context.Context, name string) (*SubagentSpec, error) {
	row := r.q.QueryRowContext(ctx, `
		SELECT id,
		       name,
		       COALESCE(display_name, ''),
		       model,
		       role,
		       COALESCE(description, ''),
		       COALESCE(skills_json, '[]'),
		       COALESCE(fallback_models_json, '[]'),
		       allowed_tools_json,
		       enabled
		  FROM sub_agents
		 WHERE name = ?`, strings.TrimSpace(name))

	var spec SubagentSpec
	var skillsJSON, fallbackJSON string
	// A NullString, not COALESCE(..., '[]') like the two lists above: NULL (unset, every tool)
	// must stay distinguishable from '[]' (set, no tool).
	var allowedJSON sql.NullString
	var enabled int
	err := row.Scan(
		&spec.ID,
		&spec.Name,
		&spec.DisplayName,
		&spec.Model,
		&spec.Role,
		&spec.Description,
		&skillsJSON,
		&fallbackJSON,
		&allowedJSON,
		&enabled,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	spec.Enabled = enabled == 1
	_ = json.Unmarshal([]byte(skillsJSON), &spec.FixedSkills)
	_ = json.Unmarshal([]byte(fallbackJSON), &spec.FallbackModels)
	if allowedJSON.Valid {
		// Non-nil even when the stored array is empty. A stored value that does not parse is
		// treated as a set, empty list (deny everything): a corrupt scope must not widen to
		// "every tool".
		spec.AllowedTools = []string{}
		_ = json.Unmarshal([]byte(allowedJSON.String), &spec.AllowedTools)
		if spec.AllowedTools == nil {
			spec.AllowedTools = []string{}
		}
	}
	if spec.DisplayName == "" {
		spec.DisplayName = spec.Name
	}
	if spec.Role == "" {
		spec.Role = "subagent"
	}
	return &spec, nil
}

func (r *SubagentCompositionRepository) Upsert(ctx context.Context, spec SubagentSpec) (bool, *SubagentSpec, error) {
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		return false, nil, fmt.Errorf("name is required")
	}
	existing, err := r.GetByName(ctx, name)
	if err != nil {
		return false, nil, err
	}

	if spec.ID == "" {
		if existing != nil {
			spec.ID = existing.ID
		} else {
			spec.ID = uuid.NewString()
		}
	}
	if strings.TrimSpace(spec.DisplayName) == "" {
		spec.DisplayName = name
	}
	if strings.TrimSpace(spec.Role) == "" {
		spec.Role = "subagent"
	}

	skillsJSON, _ := json.Marshal(spec.FixedSkills)
	fallbackJSON, _ := json.Marshal(spec.FallbackModels)
	// nil stays SQL NULL (unset); a non-nil slice, even empty, is stored as a JSON array (set).
	var allowedArg any
	if spec.AllowedTools != nil {
		b, _ := json.Marshal(spec.AllowedTools)
		allowedArg = string(b)
	}
	enabled := 0
	if spec.Enabled {
		enabled = 1
	}

	_, err = r.q.ExecContext(ctx, `
		INSERT INTO sub_agents (
			id, name, display_name, model, role, description,
			skills_json, fallback_models_json, allowed_tools_json, enabled
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			display_name = excluded.display_name,
			model = excluded.model,
			role = excluded.role,
			description = excluded.description,
			skills_json = excluded.skills_json,
			fallback_models_json = excluded.fallback_models_json,
			allowed_tools_json = excluded.allowed_tools_json,
			enabled = excluded.enabled`,
		spec.ID,
		name,
		spec.DisplayName,
		spec.Model,
		spec.Role,
		spec.Description,
		string(skillsJSON),
		string(fallbackJSON),
		allowedArg,
		enabled,
	)
	if err != nil {
		return false, nil, err
	}
	updated, err := r.GetByName(ctx, name)
	if err != nil {
		return false, nil, err
	}
	return existing == nil, updated, nil
}

// ErrNoToolNameValidator is returned when an allow-list is submitted but the caller supplied no way
// to check tool names. WHY an error and not a silent pass: an unchecked list could carry a typo, and a
// typo in an allow-list is a security-relevant mistake (the intended tool is silently not allowed, or
// worse, a misspelt name is later registered by something else). No path may skip validation.
var ErrNoToolNameValidator = errors.New("no tool-name validator was supplied, so allowed_tools cannot be checked")

// ValidateAllowedTools checks a subagent allow-list. It is the ONE check used both when a manifest is
// loaded (appstate) and when compose-subagent creates a subagent, so the two cannot disagree. It lives
// in db because db sits below both callers, and appstate cannot import agent/tools (import cycle),
// which is also why the name check itself is injected as validateName.
//
// nil names means "list unset" and always passes: an unset list keeps today's behaviour and needs no
// validator. A non-nil list, even an empty one, is a set list and requires a validator.
func ValidateAllowedTools(names []string, validateName func(string) error) error {
	if names == nil {
		return nil
	}
	if validateName == nil {
		return ErrNoToolNameValidator
	}
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("allowed_tools contains an empty tool name")
		}
		if err := validateName(name); err != nil {
			return fmt.Errorf("allowed_tools: unknown tool %q: %w", name, err)
		}
	}
	return nil
}
