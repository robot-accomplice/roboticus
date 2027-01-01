package pipeline

import (
	"context"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/session"
)

func def(name string) llm.ToolDef {
	return llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{Name: name}}
}

// personaFreezePruner supplies a FROZEN persona surface and a per-turn rank that
// deliberately disagrees with it, in both membership and order. A test that cannot
// tell the two apart proves nothing, so the rank here is never a subset of the
// persona set.
type personaFreezePruner struct {
	ranked  []llm.ToolDef
	persona []llm.ToolDef
}

func (p personaFreezePruner) PruneTools(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
	return p.ranked, agenttools.ToolSearchStats{CandidatesSelected: len(p.ranked), EmbeddingStatus: "ok"}, nil
}

func (personaFreezePruner) MandatoryFloorDefs() []llm.ToolDef {
	return []llm.ToolDef{def("request_tools"), def("recall_memory"), def(agenttools.SearchCapabilitiesName)}
}

func (p personaFreezePruner) PersonaSurfaceDefs() []llm.ToolDef { return p.persona }

func freezeTestPruner() personaFreezePruner {
	return personaFreezePruner{
		// A rank the user's wording moved: different members, different order.
		ranked: []llm.ToolDef{def("bash"), def("write_file"), def("read_inbox")},
		persona: []llm.ToolDef{
			def("slack_post_message"),
			def("read_inbox"),
			def("web_search"),
			def("calendar_list_events"),
			def("cron"),
		},
	}
}

func surfaceNames(sess *session.Session) []string {
	defs := sess.SelectedToolDefs()
	out := make([]string, 0, len(defs))
	for _, d := range defs {
		out = append(out, d.Function.Name)
	}
	return out
}

func applyFreeze(t *testing.T, policy turnpolicy.TurnEnvelopePolicy, pruner ToolPruner, id string) (*session.Session, agenttools.ToolSearchStats) {
	t.Helper()
	sess := session.New(id, "agent-1", "Test")
	stats, err := applyToolPolicy(context.Background(), policy, sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	return sess, stats
}

// WHY (KOP-419): the rendered tool schemas are the FIRST bytes of the prompt. A
// surface that differs by one tool, or by the ORDER of the same tools, is a
// different byte sequence, and llama.cpp then prefills the whole prompt again
// instead of reusing the cached prefix. The freeze exists to make those bytes
// identical on every turn of a session, so this test compares the exact
// sequence, not the set.
func TestApplyToolPolicy_FrozenPersonaSurfaceIsIdenticalAcrossTurns(t *testing.T) {
	policy := turnpolicy.TurnEnvelopePolicy{Weight: turnpolicy.TurnWeightStandard, MaxTools: 2}
	pruner := freezeTestPruner()

	first, stats := applyFreeze(t, policy, pruner, "sess-freeze-1")
	// A second turn whose ranked order moved. Only the persona surface is used,
	// so the result must not move with it.
	pruner.ranked = []llm.ToolDef{def("read_inbox"), def("bash")}
	second, _ := applyFreeze(t, policy, pruner, "sess-freeze-2")

	got, want := strings.Join(surfaceNames(first), ","), strings.Join(surfaceNames(second), ",")
	if got != want {
		t.Fatalf("the frozen surface moved between turns:\n turn 1: %s\n turn 2: %s", got, want)
	}
	if stats.EmbeddingStatus != "persona_frozen" {
		t.Errorf("EmbeddingStatus = %q, want persona_frozen", stats.EmbeddingStatus)
	}
	// MaxTools is 2 and the persona names 5 tools. The cap must NOT apply: the
	// persona set is the operator's own choice, and truncating it would both drop
	// a configured tool and reintroduce the turn-to-turn variation above.
	if len(surfaceNames(first)) <= 2 {
		t.Errorf("MaxTools truncated the persona surface: %v", surfaceNames(first))
	}
	for _, want := range []string{"slack_post_message", "read_inbox", "web_search", "calendar_list_events", "cron"} {
		if !strings.Contains(got, want) {
			t.Errorf("the frozen surface dropped persona tool %q: %v", want, got)
		}
	}
	// The ranked path's own picks must be gone: they are what varies per turn.
	for _, unwanted := range []string{"bash", "write_file"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("the ranked surface leaked tool %q into the frozen one: %v", unwanted, got)
		}
	}
}

// WHY: recall_memory must be on EVERY surface. It reads the agent's own memory and does
// not mutate the surface, so no freeze reasoning reaches it. The persona path runs its own
// filters, so it needs its own floor assertion.
//
// request_tools is NOT forced on here, and that is the point of the assertion below. The
// floor's rationale is pruner starvation, and a frozen surface is not starved: it is the
// operator's declaration. Forcing the widen tool on made the freeze unenforceable, because
// the loop's hydration paths widen from the whole-registry catalog band and the widened set
// is what the next think pass renders. See personaFloor.
//
// This REVERSES TestApplyToolPolicy_FrozenSurfaceKeepsTheMandatoryFloor, which asserted that
// both floor tools reach a frozen surface. The trade is deliberate: a persona that names no
// widen tool can no longer rescue itself from a misconfigured [toolset], and in exchange the
// frozen prefix holds.
func TestApplyToolPolicy_FrozenSurfaceKeepsRecallMemoryButNotRequestTools(t *testing.T) {
	sess, _ := applyFreeze(t, turnpolicy.TurnEnvelopePolicy{Weight: turnpolicy.TurnWeightStandard}, freezeTestPruner(), "sess-freeze-floor")
	names := strings.Join(surfaceNames(sess), ",")
	if !strings.Contains(names, "recall_memory") {
		t.Errorf("the frozen surface dropped mandatory floor tool %q: %v", "recall_memory", names)
	}
	if strings.Contains(names, agenttools.RequestToolsName) {
		t.Errorf("the frozen surface forced %q on although the persona did not name it: %v",
			agenttools.RequestToolsName, names)
	}
	// KOP-407: search_capabilities points the model at tools to load, and a frozen
	// surface cannot load them. It leaves the floor with request_tools.
	if strings.Contains(names, agenttools.SearchCapabilitiesName) {
		t.Errorf("the frozen surface forced %q on although the persona did not name it: %v",
			agenttools.SearchCapabilitiesName, names)
	}
}

// WHY: the freeze seals a surface, it does not take widening away from the operator. An
// operator who names request_tools in [toolset] is declaring "this persona may widen
// itself", and must still get the tool. This is the switch that keeps the change above a
// mechanism rather than a policy.
func TestApplyToolPolicy_FrozenSurfaceKeepsAnOperatorDeclaredRequestTools(t *testing.T) {
	pruner := freezeTestPruner()
	pruner.persona = append(pruner.persona, def(agenttools.RequestToolsName))
	sess, _ := applyFreeze(t, turnpolicy.TurnEnvelopePolicy{Weight: turnpolicy.TurnWeightStandard}, pruner, "sess-freeze-widenable")
	names := strings.Join(surfaceNames(sess), ",")
	if !strings.Contains(names, agenttools.RequestToolsName) {
		t.Errorf("the frozen surface dropped the operator-declared %q: %v",
			agenttools.RequestToolsName, names)
	}
}

// WHY: the freeze is a CACHE optimization and must never widen what a turn may do.
// A read-only turn still drops every write tool, although the persona names them.
func TestApplyToolPolicy_FrozenSurfaceStillObeysReadOnlyConfinement(t *testing.T) {
	sess := session.New("sess-freeze-ro", "agent-1", "Test")
	sess.SetReadOnlyToolSurface(true)
	policy := turnpolicy.TurnEnvelopePolicy{Weight: turnpolicy.TurnWeightStandard}
	if _, err := applyToolPolicy(context.Background(), policy, sess, freezeTestPruner()); err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	names := strings.Join(surfaceNames(sess), ",")
	// slack_post_message writes data and cron schedules work. Neither is read-only
	// exploration, so the read-only filter must drop both.
	for _, write := range []string{"slack_post_message", "cron"} {
		if strings.Contains(names, write) {
			t.Errorf("a read-only turn kept write tool %q from the persona surface: %v", write, names)
		}
	}
	if !strings.Contains(names, "read_inbox") {
		t.Errorf("a read-only turn dropped read tool read_inbox: %v", names)
	}
}

// WHY: narrowing one turn's surface costs far more than it saves, so no per-turn
// profile may override the operator's frozen set.
//
// MEASURED on loyd against llama-server: two requests with byte-identical messages
// whose `tools` arrays differed by one entry reused cache_n=0 of 87 prompt tokens.
// Tool schemas render at the HEAD of the prompt, so any membership change re-prefills
// everything. A narrowed turn therefore pays a full re-prefill, and so does the turn
// that restores the set. Recorded in production: tools_in_request ran 20, 20, 3, 20
// inside one session, and those turns took 48s, 107s, 57s and 113s.
//
// This test fails if anyone reintroduces a second tool-surface resolution path.
func TestApplyToolPolicy_PerTurnNarrowingNeverOverridesTheFreeze(t *testing.T) {
	for name, policy := range map[string]turnpolicy.TurnEnvelopePolicy{
		"lightweight":      {LightweightToolSurface: true, MaxTools: 2},
		"focused-web-read": {ToolProfile: turnpolicy.ToolProfileFocusedWebRead},
	} {
		t.Run(name, func(t *testing.T) {
			sess, stats := applyFreeze(t, policy, freezeTestPruner(), "sess-freeze-"+name)
			if stats.EmbeddingStatus != "persona_frozen" {
				t.Fatalf("%s bypassed the persona freeze (status %q); the frozen set is the only set",
					name, stats.EmbeddingStatus)
			}
			// The surface must be the persona's, not the 3-tool mandatory floor.
			if n := len(surfaceNames(sess)); n <= len(mandatoryFloorDefs(freezeTestPruner())) {
				t.Errorf("%s collapsed the surface to %d tools; the freeze was not applied", name, n)
			}
		})
	}
}

// WHY: the lightweight surface still exists for a deployment that declares no persona.
// Removing the duplicate resolution path must not delete the behaviour itself.
func TestApplyToolPolicy_LightweightWithoutPersonaKeepsTheFloor(t *testing.T) {
	pruner := freezeTestPruner()
	pruner.persona = nil
	sess, stats := applyFreeze(t, turnpolicy.TurnEnvelopePolicy{LightweightToolSurface: true}, pruner, "sess-freeze-light-none")
	if stats.EmbeddingStatus != "policy_lightweight" {
		t.Fatalf("a lightweight turn with no persona reported %q, want policy_lightweight", stats.EmbeddingStatus)
	}
	if got, want := len(surfaceNames(sess)), len(mandatoryFloorDefs(pruner)); got != want {
		t.Errorf("lightweight surface has %d tools, want the %d-tool mandatory floor", got, want)
	}
}

// WHY: the freeze is opt-in per deployment. A persona that configures no [toolset]
// must behave exactly as it did before KOP-419, on the per-turn embedding rank.
func TestApplyToolPolicy_NoPersonaConfiguredFallsBackToTheRank(t *testing.T) {
	pruner := freezeTestPruner()
	pruner.persona = nil
	sess, stats := applyFreeze(t, turnpolicy.TurnEnvelopePolicy{Weight: turnpolicy.TurnWeightStandard, MaxTools: 8}, pruner, "sess-freeze-none")
	if stats.EmbeddingStatus == "persona_frozen" {
		t.Fatal("an empty persona surface must not report a freeze")
	}
	if names := strings.Join(surfaceNames(sess), ","); !strings.Contains(names, "bash") {
		t.Errorf("the ranked surface was not used: %v", names)
	}
}

// WHY: the freeze removes RELEVANCE narrowing, never CONFINEMENT. An analysis-authoring
// turn writes an artifact and does not run commands, so bash must not reach the surface
// although the persona names it.
//
// This test exists because the first cut of the freeze cleared ToolProfile to escape the
// relevance admit-lists. The analysis-authoring execution exclusion keys off the same
// field, so clearing it disabled the exclusion as a side effect. Confinement is now a
// separate filter and this test fails if the two are merged again.
func TestApplyToolPolicy_FrozenSurfaceStillConfinesAuthoringTurns(t *testing.T) {
	pruner := freezeTestPruner()
	pruner.persona = append(pruner.persona, def("bash"))
	policy := turnpolicy.TurnEnvelopePolicy{
		Weight:               turnpolicy.TurnWeightStandard,
		RequireArtifactWrite: true,
		ToolProfile:          turnpolicy.ToolProfileFocusedAnalysisAuthoring,
	}
	sess, stats := applyFreeze(t, policy, pruner, "sess-freeze-authoring")
	if stats.EmbeddingStatus != "persona_frozen" {
		t.Fatalf("EmbeddingStatus = %q, want persona_frozen", stats.EmbeddingStatus)
	}
	names := strings.Join(surfaceNames(sess), ",")
	if strings.Contains(names, "bash") {
		t.Errorf("an authoring turn kept execution tool bash on the frozen surface: %v", names)
	}
	// The confinement drops ONE class. The rest of the frozen set must survive it.
	if !strings.Contains(names, "read_inbox") {
		t.Errorf("the authoring confinement dropped a non-execution persona tool: %v", names)
	}
}

// WHY: a context-setting turn declares MaxTools 0 with a lightweight surface, and its
// stated reason is confinement: it must not expose mutating action tools. Before the
// freeze, the no-tools surface delivered that by accident, because it returned the
// mandatory floor and the floor holds no write tool. The freeze removed the accident, so
// the rule is now stated and enforced through the read-only filter.
func TestApplyToolPolicy_FrozenSurfaceConfinesContextSettingTurns(t *testing.T) {
	policy := turnpolicy.TurnEnvelopePolicy{
		Weight:                 turnpolicy.TurnWeightLight,
		LightweightToolSurface: true,
		MaxTools:               0,
	}
	sess, stats := applyFreeze(t, policy, freezeTestPruner(), "sess-freeze-context")
	if stats.EmbeddingStatus != "persona_frozen" {
		t.Fatalf("EmbeddingStatus = %q, want persona_frozen", stats.EmbeddingStatus)
	}
	names := strings.Join(surfaceNames(sess), ",")
	for _, mutating := range []string{"slack_post_message", "cron"} {
		if strings.Contains(names, mutating) {
			t.Errorf("a context-setting turn exposed mutating tool %q: %v", mutating, names)
		}
	}
	if !strings.Contains(names, "read_inbox") {
		t.Errorf("a context-setting turn dropped read tool read_inbox: %v", names)
	}
}
