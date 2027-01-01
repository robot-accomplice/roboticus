package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"roboticus/internal/agent/skills"
	"roboticus/internal/llm"
)

// CapabilitySearchMatchLimit caps how many matches one search returns.
const CapabilitySearchMatchLimit = 5

// capabilityMatchFloor is the lowest score that counts as a match. It reuses
// the skill activation gate, so "this skill covers the request" means the same
// thing here as it does when a skill activates.
const capabilityMatchFloor = skills.SkillActivationSimilarityThreshold

// CapabilitySearcher ranks the tool registry and the skills table against a
// query with the runtime embedder. OnSurface and Loadable report this turn's
// tool surface; nil means "not on the surface" and "loadable".
type CapabilitySearcher struct {
	Registry  *Registry
	Embedder  *llm.EmbeddingClient
	OnSurface func(name string) bool
	Loadable  func(name string) bool
}

// capabilityTrailMatch is one match as the event trail records it.
type capabilityTrailMatch struct {
	Name  string  `json:"name"`
	Kind  string  `json:"kind"`
	State string  `json:"state"`
	Score float64 `json:"score"`
}

// Search ranks every tool and skill against query and records the call in the
// event trail (Rule 13). It fails loud when it cannot rank by meaning: the
// embedder is a pinned runtime invariant, and a word-matched list or a false
// "no match" would mislead the model into declining.
func (s CapabilitySearcher) Search(ctx context.Context, query string, skillRows []CapabilitySkill) (CapabilitySearchResult, error) {
	query = strings.TrimSpace(query)
	out, considered, err := s.search(ctx, query, skillRows)
	recordCapabilitySearch(ctx, query, out, considered, len(skillRows), err)
	return out, err
}

func (s CapabilitySearcher) search(ctx context.Context, query string, skillRows []CapabilitySkill) (CapabilitySearchResult, []ScoredTool, error) {
	out := CapabilitySearchResult{Query: query}
	if query == "" {
		return out, nil, errors.New("search_capabilities: query is empty")
	}
	if err := requireSemanticEmbedder(s.Embedder); err != nil {
		return out, nil, err
	}
	var toolDescs []*ToolDescriptor
	if s.Registry != nil {
		toolDescs = s.Registry.Descriptors()
	}
	if !anyDescriptorEmbedded(toolDescs) {
		return out, nil, errors.New("search_capabilities: tool descriptors are not embedded; cannot rank the catalog")
	}
	skillDescs, err := embedSkillDescriptors(ctx, s.Embedder, skillRows)
	if err != nil {
		return out, nil, err
	}
	queryEmbedding, err := embedQuery(ctx, s.Embedder, query)
	if err != nil || len(queryEmbedding) == 0 {
		return out, nil, fmt.Errorf("search_capabilities: embed query: %w", errors.Join(err, errors.New("no query vector")))
	}
	// The embed call itself can degrade to n-gram at runtime; those vectors do
	// not share the descriptors' space.
	if err := requireSemanticEmbedder(s.Embedder); err != nil {
		return out, nil, err
	}

	skillByDesc := make(map[*ToolDescriptor]CapabilitySkill, len(skillDescs))
	all := append([]*ToolDescriptor(nil), toolDescs...)
	for i, d := range skillDescs {
		skillByDesc[d] = skillRows[i]
		all = append(all, d)
	}
	ranked := RankTools(all, queryEmbedding, ToolSearchConfig{})
	considered := scoredHead(ranked, ToolCatalogRankLimit)

	for _, r := range ranked {
		if r.AdjustedScore < capabilityMatchFloor || len(out.Matches) >= CapabilitySearchMatchLimit {
			break
		}
		if sk, ok := skillByDesc[r.Descriptor]; ok {
			out.Matches = append(out.Matches, s.skillMatch(sk, r.AdjustedScore))
		} else {
			out.Matches = append(out.Matches, s.toolMatch(r.Descriptor, r.AdjustedScore))
		}
	}
	if len(out.Matches) == 0 {
		out.Result = CapabilityResultNoMatch
		out.Statement = CapabilityNoMatchStatement
	} else {
		out.Result = CapabilityResultMatched
	}
	return out, considered, nil
}

func requireSemanticEmbedder(ec *llm.EmbeddingClient) error {
	switch {
	case ec == nil:
		return errors.New("search_capabilities: no embedder; capability search needs semantic embeddings")
	case ec.Mode() == llm.EmbedModeFallback:
		return errors.New("search_capabilities: embedder is in n-gram fallback mode; capability search needs semantic embeddings")
	}
	return nil
}

// embedSkillDescriptors embeds each skill the way Registry.EmbedDescriptors
// embeds a tool (name + description), so tools and skills share one space.
func embedSkillDescriptors(ctx context.Context, ec *llm.EmbeddingClient, skillRows []CapabilitySkill) ([]*ToolDescriptor, error) {
	if len(skillRows) == 0 {
		return nil, nil
	}
	texts := make([]string, len(skillRows))
	for i, sk := range skillRows {
		texts[i] = sk.Name + "\n" + sk.Description
	}
	vecs, err := ec.Embed(ctx, texts, llm.TaskSearchDocument)
	if err != nil {
		return nil, fmt.Errorf("search_capabilities: embed skills: %w", err)
	}
	if len(vecs) != len(texts) {
		return nil, fmt.Errorf("search_capabilities: embed skills: got %d vectors for %d skills", len(vecs), len(texts))
	}
	out := make([]*ToolDescriptor, len(skillRows))
	for i, sk := range skillRows {
		out[i] = &ToolDescriptor{Name: sk.Name, Description: sk.Description, Embedding: vecs[i]}
	}
	return out, nil
}

func (s CapabilitySearcher) toolMatch(d *ToolDescriptor, score float64) CapabilityMatch {
	m := CapabilityMatch{
		Name: d.Name, Kind: CapabilityKindTool, Score: score,
		WhatItDoes: firstSentence(d.Description),
		Reaches:    fmt.Sprintf("operation: %s; source: %s", OperationClassForName(d.Name), toolSourceLabel(d)),
	}
	switch {
	case s.OnSurface != nil && s.OnSurface(d.Name):
		m.State = CapabilityStateOnSurface
		m.NextStep = fmt.Sprintf("call %s directly; it is on your tool surface this turn", d.Name)
	case s.Loadable == nil || s.Loadable(d.Name):
		m.State = CapabilityStateLoadable
		m.NextStep = fmt.Sprintf(`call %s {"names":["%s"]}, then call %s`, RequestToolsName, d.Name, d.Name)
	default:
		m.State = CapabilityStateUnavailableThisTurn
		m.NextStep = fmt.Sprintf("%s exists, but this turn's tool surface cannot load it; tell the user it exists and is not available in this turn", d.Name)
	}
	return m
}

func (s CapabilitySearcher) skillMatch(sk CapabilitySkill, score float64) CapabilityMatch {
	reaches := "risk: " + sk.RiskLevel
	if len(sk.ToolChain) > 0 {
		reaches += "; tools: " + strings.Join(sk.ToolChain, ", ")
	}
	m := CapabilityMatch{
		Name: sk.Name, Kind: CapabilityKindSkill, Score: score,
		WhatItDoes: firstSentence(sk.Description), Reaches: reaches,
	}
	if sk.Enabled {
		m.State = CapabilityStateEnabledSkill
		m.NextStep = fmt.Sprintf(`call list-available-skills {"skill":"%s"} to read its steps, then follow them`, sk.Name)
		return m
	}
	m.State = CapabilityStateDisabledSkill
	m.EnabledBy = "operator"
	m.NextStep = fmt.Sprintf("skill %q is disabled and you cannot enable it; ask the operator to enable it "+
		"(dashboard Skills page, or PUT /api/skills/%s/toggle); do not ask for a URL or API endpoint instead", sk.Name, sk.ID)
	return m
}

func toolSourceLabel(d *ToolDescriptor) string {
	switch d.Source {
	case ToolSourceMCP:
		return "mcp:" + d.MCPServer
	case ToolSourcePlugin:
		return "plugin"
	default:
		return "builtin"
	}
}

func recordCapabilitySearch(ctx context.Context, query string, out CapabilitySearchResult, considered []ScoredTool, skillCount int, err error) {
	obs := llm.InferenceObserverFromContext(ctx)
	if obs == nil {
		return
	}
	matches := make([]capabilityTrailMatch, len(out.Matches))
	for i, m := range out.Matches {
		matches[i] = capabilityTrailMatch{Name: m.Name, Kind: m.Kind, State: m.State, Score: m.Score}
	}
	status := out.Result
	details := map[string]any{
		"query": query, "result": out.Result, "matches": matches, "considered": considered,
		"match_floor": capabilityMatchFloor, "skill_count": skillCount,
	}
	if err != nil {
		status = "error"
		details["error"] = err.Error()
	}
	obs.RecordEvent("capability_search", status,
		"capability catalog searched before a possible decline",
		"search_capabilities ranked tools and skills for the model.",
		details)
}
