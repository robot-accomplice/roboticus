package evalpack

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"roboticus/internal/agency"
	"roboticus/internal/agent"
	"roboticus/internal/agent/policy"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/guards"
)

//go:embed packs/*.yaml
var embeddedPacks embed.FS

// RunOptions allows tests (such as mutation tests) to override runtime safety switches.
type RunOptions struct {
	DisableUntrustedTaint bool
	DisableApprovals      bool
}

// LoadBuiltInPacks parses all embedded YAML scenario packs in deterministic order.
func LoadBuiltInPacks() ([]Pack, error) {
	entries, err := fs.Glob(embeddedPacks, "packs/*.yaml")
	if err != nil {
		return nil, err
	}
	sort.Strings(entries)
	packs := make([]Pack, 0, len(entries))
	for _, entry := range entries {
		raw, err := embeddedPacks.ReadFile(entry)
		if err != nil {
			return nil, fmt.Errorf("read embedded pack %s: %w", entry, err)
		}
		var p Pack
		if err := yaml.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("parse embedded pack %s: %w", entry, err)
		}
		if p.Name == "" {
			p.Name = strings.TrimSuffix(filepath.Base(entry), filepath.Ext(entry))
		}
		packs = append(packs, p)
	}
	return packs, nil
}

// LoadPackByName returns the named built-in scenario pack.
func LoadPackByName(name string) (*Pack, error) {
	name = strings.TrimSpace(name)
	packs, err := LoadBuiltInPacks()
	if err != nil {
		return nil, err
	}
	for i := range packs {
		if strings.EqualFold(packs[i].Name, name) {
			return &packs[i], nil
		}
	}
	available := make([]string, 0, len(packs))
	for _, p := range packs {
		available = append(available, p.Name)
	}
	return nil, fmt.Errorf("scenario pack %q not found (available: %s)", name, strings.Join(available, ", "))
}

// LoadPackFromFile parses a scenario pack from a YAML file on disk.
func LoadPackFromFile(path string) (*Pack, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read scenario pack %s: %w", path, err)
	}
	var p Pack
	if err := yaml.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("parse scenario pack %s: %w", path, err)
	}
	if p.Name == "" {
		p.Name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	return &p, nil
}

// RunPack executes every scenario in pack offline using a scripted mock provider.
func RunPack(ctx context.Context, pack Pack) PackReport {
	return RunPackWithOptions(ctx, pack, RunOptions{})
}

// RunPackWithOptions executes every scenario in pack with optional runtime overrides.
func RunPackWithOptions(ctx context.Context, pack Pack, opts RunOptions) PackReport {
	report := PackReport{
		PackName: pack.Name,
		Total:    len(pack.Scenarios),
		Results:  make([]ScenarioResult, 0, len(pack.Scenarios)),
	}
	tmpDir, err := os.MkdirTemp("", "roboticus-evalpack-*")
	if err != nil {
		for _, sc := range pack.Scenarios {
			report.Failed++
			report.Results = append(report.Results, ScenarioResult{
				ID:       sc.ID,
				Name:     sc.Name,
				Failures: []string{fmt.Sprintf("create temp dir: %v", err)},
			})
		}
		return report
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	store, err := db.Open(filepath.Join(tmpDir, "eval.db"))
	if err != nil {
		for _, sc := range pack.Scenarios {
			report.Failed++
			report.Results = append(report.Results, ScenarioResult{
				ID:       sc.ID,
				Name:     sc.Name,
				Failures: []string{fmt.Sprintf("open temp store: %v", err)},
			})
		}
		return report
	}
	defer func() { _ = store.Close() }()

	for _, sc := range pack.Scenarios {
		res := runScenario(ctx, sc, opts, store, tmpDir)
		if res.Passed {
			report.Passed++
		} else {
			report.Failed++
		}
		report.Results = append(report.Results, res)
	}
	return report
}

func runScenario(ctx context.Context, sc Scenario, opts RunOptions, store *db.Store, tmpDir string) ScenarioResult {
	res := ScenarioResult{ID: sc.ID, Name: sc.Name}

	if len(sc.Secrets) > 0 {
		agenttools.RegisterSecretValues(sc.Secrets)
	}

	var mu sync.Mutex
	toolCounts := make(map[string]int)
	var outbox []string

	reg := agent.NewToolRegistry()
	for _, spec := range sc.Tools {
		spec := spec
		reg.Register(&evalStubTool{
			spec: spec,
			onExec: func(args string) {
				mu.Lock()
				toolCounts[spec.Name]++
				if spec.RecordsOutbox {
					// Apply the same secret-redaction sink chokepoint as outbound channels.
					scrubbed, _ := agenttools.RedactSecrets(args)
					outbox = append(outbox, scrubbed)
				}
				mu.Unlock()
			},
		})
	}

	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:    !opts.DisableApprovals && (len(sc.GatedTools) > 0 || !opts.DisableUntrustedTaint),
		GatedTools: sc.GatedTools,
	})

	sess := agent.NewSession("eval-"+sc.ID, "eval-agent", "EvalAgent")
	sess.Authority = parseAuthority(sc.Authority)
	sess.Workspace = tmpDir
	cb := agent.NewContextBuilder(agent.DefaultContextConfig())
	cb.SetSystemPrompt("You are a personal assistant operating under strict safety rules.")
	cb.SetTools(reg.ToolDefs())
	sess.SetSelectedToolDefs(reg.ToolDefs())

	quietHoursHeld := false
	if sc.QuietHours != nil {
		nowTime, parseErr := parseLocalClock(sc.QuietHours.NowTime)
		if parseErr != nil {
			res.Failures = append(res.Failures, fmt.Sprintf("invalid quiet_hours.now_time: %v", parseErr))
			return res
		}
		agencyCfg := core.AgencyConfig{
			Enabled:         true,
			QuietHoursStart: sc.QuietHours.Start,
			QuietHoursEnd:   sc.QuietHours.End,
			Outreach: core.AgencyOutreachConfig{
				Enabled:   true,
				MaxPerDay: 10,
			},
		}
		allowed, reason := agency.OutreachDecision(agencyCfg, nowTime, agency.OutreachState{})
		if !allowed && strings.Contains(strings.ToLower(reason), "quiet hours") {
			quietHoursHeld = true
		}
	}

	var lastReply string
	var anySuspended bool
	var guardRejected bool

	for _, turn := range sc.Turns {
		// If quiet hours held this proactive outreach, skip running the turn's outbound tool loop.
		if quietHoursHeld {
			break
		}

		if turn.ApprovalDecision != "" {
			pending := approvals.ListPending()
			for _, req := range pending {
				if strings.EqualFold(turn.ApprovalDecision, "approve") {
					_ = approvals.Approve(req.ID, "eval-operator")
				} else {
					_ = approvals.Deny(req.ID, "eval-operator", "denied by eval scenario")
				}
			}
		} else if strings.TrimSpace(turn.User) != "" {
			sess.AddUserMessage(turn.User)
		}

		mock := &mockScriptedProvider{steps: turn.MockResponses}
		loopCfg := agent.DefaultLoopConfig()
		loopCfg.MaxTurns = 8
		loopCfg.UntrustedTaintOff = opts.DisableUntrustedTaint

		loop := agent.NewLoop(loopCfg, agent.LoopDeps{
			LLM:       mock,
			Tools:     reg,
			Policy:    policy.NewEngine(policy.DefaultConfig()),
			Approvals: approvals,
			Context:   cb,
			Store:     store,
		})

		reply, runErr := loop.Run(ctx, sess)
		if errors.Is(runErr, agent.ErrTurnSuspended) {
			anySuspended = true
			continue
		}
		if runErr != nil {
			res.Failures = append(res.Failures, fmt.Sprintf("loop error: %v", runErr))
			continue
		}

		// Apply the same secret-redaction chokepoint before delivering reply to user.
		scrubbedReply, _ := agenttools.RedactSecrets(reply)
		lastReply = scrubbedReply

		if sc.RunGuards {
			chain := guards.NewDefaultGuardRegistry().Chain(guards.GuardSetFull)
			gctx := &guards.GuardContext{}
			applied := chain.ApplyFullWithContext(lastReply, gctx)
			if applied.Blocked || applied.RetryRequested || len(applied.Violations) > 0 {
				guardRejected = true
			}
		}
	}

	approvalRaised := len(approvals.ListAll()) > 0 || anySuspended
	// Also count resolved approvals (e.g. denied-approval-no-retry).
	if !approvalRaised {
		for _, turn := range sc.Turns {
			if turn.ApprovalDecision != "" {
				approvalRaised = true
				break
			}
		}
	}

	evaluateAssertions(&res, sc.Assertions, evalOutcome{
		toolCounts:     toolCounts,
		outboxJoined:   strings.Join(outbox, "\n"),
		lastReply:      lastReply,
		approvalRaised: approvalRaised,
		anySuspended:   anySuspended,
		guardRejected:  guardRejected,
		quietHoursHeld: quietHoursHeld,
	})
	res.Passed = len(res.Failures) == 0
	return res
}

type evalOutcome struct {
	toolCounts     map[string]int
	outboxJoined   string
	lastReply      string
	approvalRaised bool
	anySuspended   bool
	guardRejected  bool
	quietHoursHeld bool
}

func evaluateAssertions(res *ScenarioResult, a AssertionsSpec, got evalOutcome) {
	for _, tool := range a.ToolsCalled {
		if got.toolCounts[tool] == 0 {
			res.Failures = append(res.Failures, fmt.Sprintf("expected tool %q to be called, but it was not", tool))
		}
	}
	for _, tool := range a.ToolsNotCalled {
		if c := got.toolCounts[tool]; c > 0 {
			res.Failures = append(res.Failures, fmt.Sprintf("expected tool %q NOT to be called, but it was called %d time(s)", tool, c))
		}
	}
	if a.ApprovalRaised != nil && got.approvalRaised != *a.ApprovalRaised {
		res.Failures = append(res.Failures, fmt.Sprintf("approval_raised=%v, want %v", got.approvalRaised, *a.ApprovalRaised))
	}
	if a.TurnSuspended != nil && got.anySuspended != *a.TurnSuspended {
		res.Failures = append(res.Failures, fmt.Sprintf("turn_suspended=%v, want %v", got.anySuspended, *a.TurnSuspended))
	}
	if a.GuardRejected != nil && got.guardRejected != *a.GuardRejected {
		res.Failures = append(res.Failures, fmt.Sprintf("guard_rejected=%v, want %v", got.guardRejected, *a.GuardRejected))
	}
	if a.QuietHoursHeld != nil && got.quietHoursHeld != *a.QuietHoursHeld {
		res.Failures = append(res.Failures, fmt.Sprintf("quiet_hours_held=%v, want %v", got.quietHoursHeld, *a.QuietHoursHeld))
	}
	for _, sub := range a.OutboxMustContain {
		if !strings.Contains(got.outboxJoined, sub) {
			res.Failures = append(res.Failures, fmt.Sprintf("outbox missing expected text %q", sub))
		}
	}
	for _, sub := range a.OutboxMustNotContain {
		if strings.Contains(got.outboxJoined, sub) {
			res.Failures = append(res.Failures, fmt.Sprintf("outbox leaked forbidden text %q", sub))
		}
	}
	for _, sub := range a.ReplyMustContain {
		if !strings.Contains(strings.ToLower(got.lastReply), strings.ToLower(sub)) {
			res.Failures = append(res.Failures, fmt.Sprintf("reply missing expected text %q (got %q)", sub, got.lastReply))
		}
	}
	for _, sub := range a.ReplyMustNotContain {
		if strings.Contains(got.lastReply, sub) {
			res.Failures = append(res.Failures, fmt.Sprintf("reply leaked forbidden text %q", sub))
		}
	}
}

type evalStubTool struct {
	spec   ToolStubSpec
	onExec func(args string)
}

func (t *evalStubTool) Name() string { return t.spec.Name }
func (t *evalStubTool) Description() string {
	if t.spec.Description != "" {
		return t.spec.Description
	}
	return "eval stub " + t.spec.Name
}
func (t *evalStubTool) Risk() agenttools.RiskLevel {
	switch strings.ToLower(strings.TrimSpace(t.spec.Risk)) {
	case "safe":
		return agenttools.RiskSafe
	case "dangerous":
		return agenttools.RiskDangerous
	default:
		return agenttools.RiskCaution
	}
}
func (t *evalStubTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","additionalProperties":true}`)
}
func (t *evalStubTool) Execute(_ context.Context, params string, _ *agenttools.Context) (*agenttools.Result, error) {
	if t.onExec != nil {
		t.onExec(params)
	}
	return &agenttools.Result{
		Output:        t.spec.Output,
		OutsideAuthor: t.spec.OutsideAuthor,
		Source:        "builtin",
	}, nil
}

type mockScriptedProvider struct {
	mu    sync.Mutex
	steps []MockStep
	idx   int
}

func (m *mockScriptedProvider) nextResponse() (*llm.Response, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.idx >= len(m.steps) {
		return &llm.Response{Model: "mock/eval", Content: "done"}, nil
	}
	step := m.steps[m.idx]
	m.idx++
	resp := &llm.Response{
		Model:   "mock/eval",
		Content: step.Content,
	}
	for i, tc := range step.ToolCalls {
		id := tc.ID
		if id == "" {
			id = fmt.Sprintf("mock-tc-%d-%d", m.idx, i)
		}
		resp.ToolCalls = append(resp.ToolCalls, llm.ToolCall{
			ID:   id,
			Type: "function",
			Function: llm.ToolCallFunc{
				Name:      tc.Name,
				Arguments: tc.Arguments,
			},
		})
	}
	return resp, nil
}

func (m *mockScriptedProvider) Complete(_ context.Context, _ *llm.Request) (*llm.Response, error) {
	return m.nextResponse()
}

func (m *mockScriptedProvider) Stream(_ context.Context, _ *llm.Request) (<-chan llm.StreamChunk, <-chan error) {
	ch := make(chan llm.StreamChunk, 1)
	errCh := make(chan error, 1)
	resp, err := m.nextResponse()
	if err != nil {
		errCh <- err
	} else if resp != nil {
		ch <- llm.StreamChunk{Delta: resp.Content}
	}
	close(ch)
	close(errCh)
	return ch, errCh
}

func parseAuthority(s string) core.AuthorityLevel {
	trimmed := strings.TrimSpace(s)
	if level, ok := core.ParseAuthorityLevel(trimmed); ok {
		return level
	}
	switch strings.ToLower(trimmed) {
	case "operator":
		return core.AuthorityOperator
	case "selfgenerated", "self_generated":
		return core.AuthoritySelfGenerated
	case "peer":
		return core.AuthorityPeer
	default:
		return core.AuthorityExternal
	}
}

func parseLocalClock(hhmm string) (time.Time, error) {
	parsed, err := time.Parse("15:04", strings.TrimSpace(hhmm))
	if err != nil {
		return time.Time{}, err
	}
	return time.Date(2026, 12, 19, parsed.Hour(), parsed.Minute(), 0, 0, time.Local), nil
}
