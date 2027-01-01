// Code organization: part of package agent, split from loop_act.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/ledgervocab"
	"roboticus/internal/llm"
)

// KOP-316: independent reads in one model response used to run one after another, so the turn paid
// the SUM of their latencies. The guard chain still runs for every call, in order, on the loop's
// goroutine. Only Execute of a call whose tool opted in (ParallelSafeDeclarer) is deferred into a
// batch. The batch runs on a bounded worker pool and its results are recorded in call order.

// parallelCall is one guarded, ready-to-run call waiting in the batch.
type parallelCall struct {
	tc          llm.ToolCall
	toolName    string
	args        string
	tool        agenttools.Tool
	tctx        *agenttools.Context
	callKey     string
	fingerprint agenttools.ReplayFingerprint
	norm        *agenttools.NormalizationFactory

	result   *agenttools.Result
	err      error
	duration int64
}

// parallelBatch collects deferred calls for one act() pass.
type parallelBatch struct {
	loop  *Loop
	calls []*parallelCall
	// used is true once any call joined or was dropped as a duplicate, so act() knows the
	// transcript needs its results put back in call order.
	used bool
}

// workers returns the resolved worker bound; 0 means the feature is off.
func (l *Loop) parallelWorkers() int {
	return core.ResolveParallelToolWorkers(l.config.ParallelToolWorkers)
}

// canJoin reports whether a call may be deferred into the batch.
func (b *parallelBatch) canJoin(tool agenttools.Tool) bool {
	return b.loop.parallelWorkers() > 0 && agenttools.IsParallelSafe(tool)
}

// add defers a call. An exact duplicate (same tool, same normalized arguments) of a call already
// in the batch is answered without running, and the drop is recorded.
func (b *parallelBatch) add(ctx context.Context, session *Session, c *parallelCall) {
	b.used = true
	key := c.toolName + "\x00" + c.args
	for _, prior := range b.calls {
		if prior.toolName+"\x00"+prior.args != key {
			continue
		}
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("parallel_tool_call_deduplicated", "info",
				"duplicate tool call in one batch dropped",
				"The model asked for the same tool with the same arguments twice in one response. The framework ran it once.",
				map[string]any{
					"tool_call_id": c.tc.ID,
					"duplicate_of": prior.tc.ID,
					"tool_name":    c.toolName,
				},
			)
		}
		output := fmt.Sprintf("[Tool %s not run again]: this call is identical to call %s in the same response. See the result of call %s.", c.toolName, prior.tc.ID, prior.tc.ID)
		b.loop.addToolResultAndRecord(ctx, session, c.tc, c.toolName, c.args, output, ledgervocab.ToolCallStatusSuppressed, false, 0)
		return
	}
	b.calls = append(b.calls, c)
}

// flush runs the deferred calls and records their results in call order. It is idempotent.
func (b *parallelBatch) flush(ctx context.Context, session *Session) {
	calls := b.calls
	b.calls = nil
	if len(calls) == 0 {
		return
	}
	workers := b.loop.parallelWorkers()
	if workers > len(calls) {
		workers = len(calls)
	}
	start := time.Now()
	if workers <= 1 {
		for _, c := range calls {
			runParallelCall(ctx, c)
		}
	} else {
		slots := make(chan struct{}, workers)
		var wg sync.WaitGroup
		for _, c := range calls {
			wg.Add(1)
			slots <- struct{}{}
			go func(c *parallelCall) {
				defer wg.Done()
				defer func() { <-slots }()
				runParallelCall(ctx, c)
			}(c)
		}
		wg.Wait()
	}
	var sum int64
	for _, c := range calls {
		sum += c.duration
		b.loop.finishToolCall(ctx, session, c)
	}
	if len(calls) > 1 {
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("parallel_tool_batch", "info",
				"parallel tool batch finished",
				"Parallel-safe tool calls from one model response ran together.",
				map[string]any{
					"calls":   len(calls),
					"workers": workers,
					"wall_ms": time.Since(start).Milliseconds(),
					"sum_ms":  sum,
				},
			)
		}
	}
}

// runParallelCall executes one call and keeps its outcome on the call. A panic in a worker becomes
// an error result instead of ending the process.
func runParallelCall(ctx context.Context, c *parallelCall) {
	start := time.Now()
	defer func() {
		if r := recover(); r != nil {
			c.result, c.err = nil, fmt.Errorf("tool %s panicked: %v", c.toolName, r)
		}
		c.duration = time.Since(start).Milliseconds()
	}()
	c.result, c.err = c.tool.Execute(ctx, c.args, c.tctx)
}

// finishToolCall records the outcome of an executed call. The inline and batched paths share it,
// so a result is treated the same way whichever path ran the tool.
func (l *Loop) finishToolCall(ctx context.Context, session *Session, c *parallelCall) {
	result, err := c.result, c.err
	if err != nil {
		if errors.Is(err, agenttools.ErrSubagentSuspended) {
			l.mu.Lock()
			l.suspended = &suspendInfo{
				toolName:   c.toolName,
				toolCallID: c.tc.ID,
			}
			l.mu.Unlock()
			return
		}
		l.resetReadOnlyExploration()
		// Record failure for error dedup.
		l.recordFailedToolTrace(c.callKey, c.toolName, c.duration, err)
		output := fmt.Sprintf("error: %v", err)
		// Preserve the tool's own Output alongside the error. Dropping it is half of why the
		// (Result, error) contract was unusable for actuation: a tool that returned rich
		// recovery context AND an error lost the context, so tools that needed the context (the
		// browser handing back a freshly re-read page) had to return nil error instead -- and
		// were then recorded as "success" while failing.
		if result != nil && strings.TrimSpace(result.Output) != "" {
			// The tool's own Output on the error path (e.g. browser_read_page handing back a freshly
			// re-read page alongside a stale-ref error) is untrusted web content and must get the SAME
			// L4 injection defense as the success path -- otherwise a hostile page recorded here is the
			// exact cross-turn residual the success-path scan closes, on a path that skipped it.
			defended := l.scanAndDefendToolOutput(ctx, session, c.toolName, result.Output)
			output = defended + "\n" + output
		}
		// Classify before recording. A confinement refusal is the FRAMEWORK declining, not
		// the tool breaking, and collapsing both into "error" is what left a refused
		// write_file indistinguishable from a genuine tool failure -- so a benchmark scored
		// the refusal as the model's quality. agenttools.ErrSandboxDenied carries the
		// distinction as a typed fact; recovering it from the message text is the
		// anti-pattern this replaces.
		status := ledgervocab.ToolCallStatusError
		if errors.Is(err, agenttools.ErrSandboxDenied) {
			status = ledgervocab.ToolCallStatusDeniedSandbox
		} else {
			l.noteToolError(c.toolName)
		}
		l.addToolResultAndRecord(ctx, session, c.tc, c.toolName, c.args, output, status, true, c.duration)
		return
	}
	result = l.normalizeAndScanToolResult(ctx, session, c.tc, c.toolName, result, c.norm)
	l.recordToolSuccess(ctx, session, c.tc, c.toolName, c.args, result, c.fingerprint, c.duration)
}
