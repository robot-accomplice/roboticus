package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"roboticus/internal/db"
)

// SearchCapabilitiesName is the model-visible name of the capability search tool.
const SearchCapabilitiesName = "search_capabilities"

// Capability kinds, states and results. They are structured fields of the tool
// result, so the model reads a state, not prose it must interpret.
const (
	CapabilityKindTool  = "tool"
	CapabilityKindSkill = "skill"

	// CapabilityStateOnSurface: the tool is callable this turn.
	CapabilityStateOnSurface = "on_surface"
	// CapabilityStateLoadable: the tool is in the catalog; request_tools loads it.
	CapabilityStateLoadable = "loadable"
	// CapabilityStateUnavailableThisTurn: the tool exists, but this turn's
	// surface cannot widen to it (frozen surface or read-only turn).
	CapabilityStateUnavailableThisTurn = "unavailable_this_turn"
	// CapabilityStateEnabledSkill: the skill is enabled and can be used.
	CapabilityStateEnabledSkill = "enabled_skill"
	// CapabilityStateDisabledSkill: the skill exists; only the operator can enable it.
	CapabilityStateDisabledSkill = "disabled_skill"

	CapabilityResultMatched = "matched"
	CapabilityResultNoMatch = "no_match"

	// CapabilityNoMatchStatement is the plain result when nothing in the
	// catalog is near the query.
	CapabilityNoMatchStatement = "no catalog capability covers this"
)

// CapabilitySkill is one row of the skills table, enabled or disabled.
type CapabilitySkill struct {
	ID          string
	Name        string
	Description string
	RiskLevel   string
	Enabled     bool
	ToolChain   []string
}

// CapabilityMatch is one catalog capability that covers the query.
type CapabilityMatch struct {
	Name       string  `json:"name"`
	Kind       string  `json:"kind"`
	State      string  `json:"state"`
	Score      float64 `json:"score"`
	WhatItDoes string  `json:"what_it_does"`
	Reaches    string  `json:"reaches"`
	// EnabledBy names who can make a disabled skill usable. It is set only
	// when the agent itself cannot do it.
	EnabledBy string `json:"enabled_by,omitempty"`
	NextStep  string `json:"next_step"`
}

// CapabilitySearchResult is the structured output of search_capabilities.
type CapabilitySearchResult struct {
	Query     string            `json:"query"`
	Result    string            `json:"result"`
	Matches   []CapabilityMatch `json:"matches,omitempty"`
	Statement string            `json:"statement,omitempty"`
}

// SearchCapabilitiesTool lets the model search every registered tool and
// every skill (enabled or not) by meaning before it says a capability is
// missing. KOP-407: a disabled skill covered the request, the agent could not
// see it, and it asked the operator for an API endpoint instead.
type SearchCapabilitiesTool struct{}

func (t *SearchCapabilitiesTool) Name() string { return SearchCapabilitiesName }
func (t *SearchCapabilitiesTool) Description() string {
	return "Search every tool and skill you have, by meaning, including tools not loaded this turn and disabled skills. " +
		"Call this BEFORE you tell the user that something is not possible or that a capability, integration or tool is missing. " +
		"Each match says what it does, what it reaches, and the exact next step to use it. " +
		"Never ask the operator for a URL or API endpoint as a substitute for a capability; search first."
}
func (t *SearchCapabilitiesTool) Risk() RiskLevel { return RiskSafe }
func (t *SearchCapabilitiesTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"What the user wants done, in plain words"}},"required":["query"]}`)
}

func (t *SearchCapabilitiesTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("search_capabilities: invalid params: %w", err)
	}
	if tctx == nil || tctx.SearchCapabilities == nil {
		return nil, errors.New("search_capabilities: capability search is not wired in this runtime")
	}
	if tctx.Store == nil {
		return nil, errors.New("search_capabilities: no skill store; cannot search skills")
	}
	skills, err := loadCapabilitySkills(ctx, tctx.Store)
	if err != nil {
		return nil, err
	}
	out, err := tctx.SearchCapabilities(ctx, args.Query, skills)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("search_capabilities: encode result: %w", err)
	}
	return &Result{Output: string(data), Outcome: OutcomeSuccess}, nil
}

// loadCapabilitySkills reads every skill row, enabled and disabled. A disabled
// skill is still a capability the operator can turn on.
func loadCapabilitySkills(ctx context.Context, store db.Querier) ([]CapabilitySkill, error) {
	rows, err := db.NewSkillsRepository(store).List(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("search_capabilities: read skills: %w", err)
	}
	out := make([]CapabilitySkill, 0, len(rows))
	for _, r := range rows {
		s := CapabilitySkill{ID: r.ID, Name: r.Name, Description: r.Description, RiskLevel: r.RiskLevel, Enabled: r.Enabled}
		_ = json.Unmarshal([]byte(r.ToolChainJSON), &s.ToolChain) // a malformed chain only drops the "reaches" detail
		out = append(out, s)
	}
	return out, nil
}

// firstSentence is the one-line "what it does" of a description.
func firstSentence(description string) string {
	s := strings.TrimSpace(description)
	if idx := strings.IndexAny(s, ".\n"); idx > 0 {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}
