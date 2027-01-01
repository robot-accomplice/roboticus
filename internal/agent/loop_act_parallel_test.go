package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/ledgervocab"
	"roboticus/internal/llm"
)

// KOP-316: one model response often asks for several independent reads. Run serially, the turn
// pays the sum of their latencies. These tests pin WHY the batch is safe and bounded: only tools
// that opted in run together, results stay in call order, and one key turns the feature off.

// probe measures how many Execute calls overlap. A call that overlaps nothing proves the loop ran
// serially; the rendezvous makes a serial loop fail fast instead of hanging.
type probe struct {
	mu      sync.Mutex
	running int
	peak    int
	runs    map[string]int
	// rendezvous, when > 0, blocks each call until that many are inside Execute at once.
	rendezvous int
	released   chan struct{}
	once       sync.Once
}

func newProbe(rendezvous int) *probe {
	return &probe{runs: map[string]int{}, rendezvous: rendezvous, released: make(chan struct{})}
}

func (p *probe) enter(ctx context.Context, args string) error {
	p.mu.Lock()
	p.running++
	if p.running > p.peak {
		p.peak = p.running
	}
	p.runs[args]++
	p.mu.Unlock()
	defer func() { p.mu.Lock(); p.running--; p.mu.Unlock() }()
	if p.rendezvous == 0 {
		return nil
	}
	p.mu.Lock()
	if p.running >= p.rendezvous {
		p.once.Do(func() { close(p.released) })
	}
	p.mu.Unlock()
	deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	select {
	case <-p.released:
		return nil
	case <-deadline.Done():
		return fmt.Errorf("calls never overlapped: the loop ran them serially")
	}
}

type probeTool struct {
	name string
	safe bool
	p    *probe
}

func (t *probeTool) Name() string                     { return t.name }
func (t *probeTool) Description() string              { return "probe" }
func (t *probeTool) Risk() agenttools.RiskLevel       { return agenttools.RiskSafe }
func (t *probeTool) ParameterSchema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t *probeTool) ParallelSafe() bool               { return t.safe }
func (t *probeTool) Execute(ctx context.Context, args string, _ *agenttools.Context) (*agenttools.Result, error) {
	if err := t.p.enter(ctx, args); err != nil {
		return nil, err
	}
	return &agenttools.Result{Output: "out:" + args, Source: "builtin"}, nil
}

func parallelFixture(t *testing.T, workers int, tools ...agenttools.Tool) (*Loop, *Session, *recordingObserver, context.Context) {
	t.Helper()
	reg := NewToolRegistry()
	var defs []llm.ToolDef
	for _, tl := range tools {
		reg.Register(tl)
		defs = append(defs, llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{Name: tl.Name()}})
	}
	cfg := DefaultLoopConfig()
	cfg.ParallelToolWorkers = workers
	loop := NewLoop(cfg, LoopDeps{Tools: reg, Recorder: &recordingToolCallRecorder{}})
	sess := NewSession("sess-par", "agent", "Par")
	sess.SetSelectedToolDefs(defs)
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-par"), obs)
	return loop, sess, obs, ctx
}

func parCall(id, name, args string) llm.ToolCall {
	return llm.ToolCall{ID: id, Type: "function", Function: llm.ToolCallFunc{Name: name, Arguments: args}}
}

func resultOrder(s *Session) []string {
	var ids []string
	for _, m := range s.Messages() {
		if m.Role == "tool" {
			ids = append(ids, m.ToolCallID)
		}
	}
	return ids
}

func wantOrder(t *testing.T, s *Session, want ...string) {
	t.Helper()
	got := resultOrder(s)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("tool results in order %v, want call order %v", got, want)
	}
}

func TestAct_ParallelSafeCallsRunTogetherAndRecordInCallOrder(t *testing.T) {
	p := newProbe(3)
	loop, sess, _, ctx := parallelFixture(t, 0, &probeTool{name: "read_a", safe: true, p: p})
	sess.AddAssistantMessage("", []llm.ToolCall{
		parCall("c1", "read_a", `{"n":1}`), parCall("c2", "read_a", `{"n":2}`), parCall("c3", "read_a", `{"n":3}`),
	})
	if _, err := loop.act(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if p.peak != 3 {
		t.Fatalf("peak concurrency %d, want 3: independent reads must overlap", p.peak)
	}
	wantOrder(t, sess, "c1", "c2", "c3")
	for _, m := range sess.Messages() {
		if m.Role == "tool" && m.ToolFailed {
			t.Fatalf("call %s failed: %s", m.ToolCallID, m.Content)
		}
	}
}

// A tool that did not opt in may hold state a sibling call changes (browser refs, a cursor).
// Read-only risk alone is not proof of independence.
func TestAct_ToolWithoutOptInNeverOverlaps(t *testing.T) {
	p := newProbe(0)
	loop, sess, _, ctx := parallelFixture(t, 0, &probeTool{name: "read_b", safe: false, p: p})
	sess.AddAssistantMessage("", []llm.ToolCall{
		parCall("c1", "read_b", `{"n":1}`), parCall("c2", "read_b", `{"n":2}`), parCall("c3", "read_b", `{"n":3}`),
	})
	if _, err := loop.act(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if p.peak != 1 {
		t.Fatalf("peak concurrency %d, want 1 for a tool that did not opt in", p.peak)
	}
	wantOrder(t, sess, "c1", "c2", "c3")
}

func TestAct_WorkerBoundCapsConcurrency(t *testing.T) {
	p := newProbe(2)
	loop, sess, _, ctx := parallelFixture(t, 2, &probeTool{name: "read_a", safe: true, p: p})
	var calls []llm.ToolCall
	for i := 1; i <= 6; i++ {
		calls = append(calls, parCall(fmt.Sprintf("c%d", i), "read_a", fmt.Sprintf(`{"n":%d}`, i)))
	}
	sess.AddAssistantMessage("", calls)
	if _, err := loop.act(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if p.peak != 2 {
		t.Fatalf("peak concurrency %d, want exactly the bound 2", p.peak)
	}
	wantOrder(t, sess, "c1", "c2", "c3", "c4", "c5", "c6")
}

// The default (0) is core.DefaultParallelToolWorkers, so an operator who sets nothing is bounded.
func TestAct_DefaultWorkerBound(t *testing.T) {
	n := core.DefaultParallelToolWorkers + 3
	p := newProbe(core.DefaultParallelToolWorkers)
	loop, sess, _, ctx := parallelFixture(t, 0, &probeTool{name: "read_a", safe: true, p: p})
	var calls []llm.ToolCall
	for i := 1; i <= n; i++ {
		calls = append(calls, parCall(fmt.Sprintf("c%d", i), "read_a", fmt.Sprintf(`{"n":%d}`, i)))
	}
	sess.AddAssistantMessage("", calls)
	if _, err := loop.act(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if p.peak != core.DefaultParallelToolWorkers {
		t.Fatalf("peak %d, want default bound %d", p.peak, core.DefaultParallelToolWorkers)
	}
}

// One key disables the whole feature: the operator's way back to the serial loop.
func TestAct_NegativeWorkersDisablesParallelism(t *testing.T) {
	p := newProbe(0)
	loop, sess, _, ctx := parallelFixture(t, -1, &probeTool{name: "read_a", safe: true, p: p})
	sess.AddAssistantMessage("", []llm.ToolCall{parCall("c1", "read_a", `{"n":1}`), parCall("c2", "read_a", `{"n":2}`)})
	if _, err := loop.act(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if p.peak != 1 {
		t.Fatalf("peak %d with parallelism disabled, want 1", p.peak)
	}
	wantOrder(t, sess, "c1", "c2")
}

// A call that cannot join the batch (not opted in) must see the results of the calls before it
// and run before the calls after it, so a stateful tool keeps the order the model wrote.
func TestAct_NonSafeCallSplitsTheBatchInOrder(t *testing.T) {
	p := newProbe(0)
	loop, sess, _, ctx := parallelFixture(t, 0,
		&probeTool{name: "read_a", safe: true, p: p}, &probeTool{name: "read_b", safe: false, p: p})
	sess.AddAssistantMessage("", []llm.ToolCall{
		parCall("c1", "read_a", `{"n":1}`), parCall("c2", "read_b", `{"n":2}`), parCall("c3", "read_a", `{"n":3}`),
	})
	if _, err := loop.act(ctx, sess); err != nil {
		t.Fatal(err)
	}
	wantOrder(t, sess, "c1", "c2", "c3")
}

// A guard blocks a call in the middle of a batch. Its result is recorded at once; the batch's
// results come later. The session must still show them in call order.
func TestAct_GuardBlockedCallKeepsCallOrder(t *testing.T) {
	p := newProbe(0)
	loop, sess, _, ctx := parallelFixture(t, 0, &probeTool{name: "read_a", safe: true, p: p})
	loop.failedCalls[`read_a:{"n":2}`] = 2 // error dedup suppresses c2 before it runs
	sess.AddAssistantMessage("", []llm.ToolCall{
		parCall("c1", "read_a", `{"n":1}`), parCall("c2", "read_a", `{"n":2}`), parCall("c3", "read_a", `{"n":3}`),
	})
	if _, err := loop.act(ctx, sess); err != nil {
		t.Fatal(err)
	}
	wantOrder(t, sess, "c1", "c2", "c3")
	if p.runs[`{"n":2}`] != 0 {
		t.Fatal("the suppressed call must not run")
	}
}

// Rule 13: an exact duplicate in one batch is dropped, answered, and recorded.
func TestAct_ExactDuplicateInBatchIsDroppedAndRecorded(t *testing.T) {
	p := newProbe(0)
	loop, sess, obs, ctx := parallelFixture(t, 0, &probeTool{name: "read_a", safe: true, p: p})
	sess.AddAssistantMessage("", []llm.ToolCall{
		parCall("c1", "read_a", `{"n":1}`), parCall("c2", "read_a", `{"n":1}`), parCall("c3", "read_a", `{"n":2}`),
	})
	if _, err := loop.act(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if p.runs[`{"n":1}`] != 1 {
		t.Fatalf("duplicate ran %d time(s), want 1", p.runs[`{"n":1}`])
	}
	wantOrder(t, sess, "c1", "c2", "c3") // every call id is answered
	for _, m := range sess.Messages() {
		if m.ToolCallID == "c2" && m.ToolStatus != ledgervocab.ToolCallStatusSuppressed {
			t.Fatalf("dropped duplicate status %q, want %q", m.ToolStatus, ledgervocab.ToolCallStatusSuppressed)
		}
	}
	var found bool
	for _, e := range obs.snapshot() {
		if e.eventType == "parallel_tool_call_deduplicated" {
			found = true
			if e.details["tool_call_id"] != "c2" || e.details["duplicate_of"] != "c1" {
				t.Fatalf("event details %v, want tool_call_id c2 duplicate_of c1", e.details)
			}
		}
	}
	if !found {
		t.Fatal("no parallel_tool_call_deduplicated event recorded")
	}
}

// Rule 13: the batch itself is on the trail, so a slow turn can be traced to it.
func TestAct_BatchRecordsAnEvent(t *testing.T) {
	p := newProbe(0)
	loop, sess, obs, ctx := parallelFixture(t, 0, &probeTool{name: "read_a", safe: true, p: p})
	sess.AddAssistantMessage("", []llm.ToolCall{parCall("c1", "read_a", `{"n":1}`), parCall("c2", "read_a", `{"n":2}`)})
	if _, err := loop.act(ctx, sess); err != nil {
		t.Fatal(err)
	}
	for _, e := range obs.snapshot() {
		if e.eventType == "parallel_tool_batch" {
			if e.details["calls"] != 2 || e.details["workers"] != 2 /* min(calls, bound) */ {
				t.Fatalf("batch event details %v", e.details)
			}
			return
		}
	}
	t.Fatal("no parallel_tool_batch event recorded")
}

func TestResolveParallelToolWorkers(t *testing.T) {
	for in, want := range map[int]int{0: core.DefaultParallelToolWorkers, 1: 1, 7: 7, -1: 0, -9: 0} {
		if got := core.ResolveParallelToolWorkers(in); got != want {
			t.Errorf("ResolveParallelToolWorkers(%d) = %d, want %d", in, got, want)
		}
	}
}
