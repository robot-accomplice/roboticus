package modelbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"roboticus/internal/agent"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turndiag"
)

// fileWriteToolNames are the tools whose invocation DELIVERS an artifact to
// disk. Their arguments carry the code the model wrote — the coding grader's
// fallback source when the chat response only summarizes the work (defect #3).
var fileWriteToolNames = map[string]bool{
	"write_file": true, "create_file": true, "append_file": true, "edit_file": true,
}

func bareToolName(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	if i := strings.LastIndex(s, "."); i >= 0 {
		s = s[i+1:]
	}
	return s
}

// TurnToolEvidence summarizes the tool_calls ledger for a turn: the code written
// to disk (for the coding grader) and whether a value-bearing tool succeeded (for
// the TOOL_USE grade). Read once so a single ledger pass populates both.
type TurnToolEvidence struct {
	WrittenArtifact      string
	ToolSucceeded        bool
	SucceededTools       []string
	RecallMemoryAllEmpty bool
	ToolOutput           string
	// ToolAttempted is true when the turn invoked any tool, successful or not.
	ToolAttempted bool
	// LedgerConsulted records that the ledger was actually read for this turn, so a consulted
	// ledger that found nothing is distinguishable from no ledger at all. See
	// llm.ResponseEvidence.LedgerConsulted for why that distinction decides a grade.
	LedgerConsulted bool
	// LedgerReaped records that the turn's record no longer exists: retention deleted the session
	// with its turns and tool_calls. That is missing evidence, not a turn without tools, so the
	// ledger is NOT consulted and a rescore keeps the grade made while the evidence existed.
	LedgerReaped bool
	// Faults are the ledger's non-success calls, reported verbatim.
	//
	// A failed tool call used to leave no trace here: output was kept only from success rows and
	// duration_ms was read and discarded, so a write the sandbox refused was indistinguishable
	// from a model that chose to write nothing. The benchmark then scored the framework's refusal
	// as the model's quality.
	//
	// This stays a DUMB collector. It does not decide which failures are policy denials or which
	// durations are implausibly fast; that is the detector's job, kept separate so the collector
	// cannot filter away evidence a later signal turns out to need.
	Faults []llm.ToolFault
	// LedgerFault describes a failure to READ the ledger, empty when the read was clean.
	//
	// It is carried rather than logged. A read failure is not a runtime error to announce, it is
	// a GRADING fact: it says this row's tool signals are missing rather than absent, which is
	// the one thing a zero value cannot say for itself. Logging it wrote a wall of red through
	// the middle of the benchmark table, which reads as the application falling over when the
	// actual impact is one deduction on one row. The rationale column is where a grading fact
	// belongs, on the row it affects.
	LedgerFault string
}

// TurnToolEvidenceFromStore reads the tool_calls ledger for turnID and derives
// both grading signals in one pass:
//   - WrittenArtifact: the `content` of each file-write tool's arguments_json.
//   - ToolSucceeded: a tool ran with status=success and a non-empty output —
//     real tool INVOCATION evidence that grounds TOOL_USE independent of chat
//     phrasing (defect #5). No-op/transport-only successes are excluded by the
//     non-empty-output requirement.
func TurnToolEvidenceFromStore(ctx context.Context, store *db.Store, turnID string) TurnToolEvidence {
	var ev TurnToolEvidence
	if store == nil || strings.TrimSpace(turnID) == "" {
		return ev
	}
	// A turn that no longer exists was reaped by retention with its whole ledger. Zero ledger rows
	// then mean "the evidence is gone", not "the model called no tools" (v1.7.0 premortem,
	// finding 4), so the ledger is not consulted.
	var one int
	switch err := store.QueryRowContext(ctx, `SELECT 1 FROM turns WHERE id = ?`, turnID).Scan(&one); {
	case errors.Is(err, sql.ErrNoRows):
		ev.LedgerReaped = true
		return ev
	case err != nil:
		ev.LedgerFault = "turn record unreadable; graded on chat text alone"
		return ev
	}
	// Consulted from here on: the query ran. A failure below is recorded as a FAULT, which is a
	// third state again, and must not read as "the model called no tools".
	ev.LedgerConsulted = true
	rows, err := db.NewRouteQueries(store).ListToolCallsByTurn(ctx, turnID)
	if err != nil {
		// Never swallow this. Returning zero evidence silently is indistinguishable
		// from "the model called no tools", and that is exactly how a query naming a
		// column the table does not have (arguments_json, where the schema says input)
		// graded every benchmark on chat phrasing alone without one word of complaint:
		// tool grounding, written-artifact recovery, and answer-grounding all read as
		// absent rather than as broken.
		ev.LedgerFault = "tool ledger unreadable; graded on chat text alone"
		// Unreadable is NOT consulted: falling back to chat text is correct here, and suppressing
		// the fallback would grade a row on evidence nobody could obtain.
		ev.LedgerConsulted = false
		return ev
	}
	defer func() { _ = rows.Close() }()
	var parts, outputs []string
	unreadable := 0
	recallEmptyCount, recallNonEmptyCount := 0, 0
	for rows.Next() {
		var id, tid, toolName, argsJSON, output, status, createdAt string
		var durationMs int64
		if err := rows.Scan(&id, &tid, &toolName, &argsJSON, &output, &status, &durationMs, &createdAt); err != nil {
			unreadable++
			continue
		}
		ev.ToolAttempted = true
		if strings.EqualFold(strings.TrimSpace(status), "success") {
			if strings.TrimSpace(output) != "" {
				bare := bareToolName(toolName)
				ev.ToolSucceeded = true
				ev.SucceededTools = append(ev.SucceededTools, bare)
				outputs = append(outputs, output)
				if bare == "recall_memory" {
					if isAllRecallEmptyOutput(output) {
						recallEmptyCount++
					} else {
						recallNonEmptyCount++
					}
				}
			}
		} else {
			// Carried, not judged. durationMs was previously scanned and thrown away, which
			// discarded the "refused before it could have touched the disk" signal entirely.
			ev.Faults = append(ev.Faults, llm.ToolFault{
				ToolName:   toolName,
				Status:     status,
				Output:     output,
				DurationMs: durationMs,
			})
		}
		if fileWriteToolNames[bareToolName(toolName)] {
			var args struct {
				Content string `json:"content"`
				Text    string `json:"text"`
				Body    string `json:"body"`
			}
			if err := json.Unmarshal([]byte(argsJSON), &args); err == nil {
				if written := firstNonEmpty(args.Content, args.Text, args.Body); written != "" {
					parts = append(parts, written)
				}
			}
		}
	}
	// Pick ONE artifact, never a concatenation. Joining every written file produced a buffer
	// with two `package` clauses the moment a model did the right thing and wrote its solution
	// alongside a test file: the Go parser fails on the second clause, extraction returns
	// nothing, and the CODING oracle scores 0.05 -- so the better the model behaved, the worse
	// it scored, and an iterative model that wrote then edited got both revisions glued
	// together. Prefer the last non-test file written (the final revision of the solution),
	// falling back to the last write of any kind.
	if unreadable > 0 {
		ev.LedgerFault = fmt.Sprintf("%d tool call(s) unreadable, invisible to grading", unreadable)
	}
	ev.WrittenArtifact = pickPrimaryArtifact(parts)
	ev.RecallMemoryAllEmpty = recallEmptyCount > 0 && recallNonEmptyCount == 0
	ev.ToolOutput = strings.Join(outputs, "\n")
	return ev
}

func isAllRecallEmptyOutput(output string) bool {
	seen := 0
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(line), "recall_empty:") {
			return false
		}
		seen++
	}
	return seen > 0
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func MarshalExercisePhaseTimings(t *llm.ExercisePhaseTimings) string {
	if t == nil {
		return ""
	}
	b, err := json.Marshal(t)
	if err != nil {
		return ""
	}
	return string(b)
}

func ExercisePhaseTimingsFromStore(ctx context.Context, store *db.Store, turnID string) *llm.ExercisePhaseTimings {
	if store == nil || strings.TrimSpace(turnID) == "" {
		return nil
	}
	diag, err := db.NewRouteQueries(store).ScanTurnDiagnostics(ctx, turnID)
	if err != nil {
		return nil
	}
	timings := &llm.ExercisePhaseTimings{
		TotalMs:                diag.TotalMs,
		InferenceAttempts:      int(diag.InferenceAttempts),
		ToolCallCount:          int(diag.ToolCallCount),
		GuardRetryCount:        int(diag.GuardRetryCount),
		ReplaySuppressionCount: int(diag.ReplaySuppressionCount),
		StageMs:                make(map[string]int64),
	}
	eventsRows, err := db.NewRouteQueries(store).ListTurnDiagnosticEvents(ctx, turnID)
	if err == nil {
		defer func() { _ = eventsRows.Close() }()
		for eventsRows.Next() {
			var (
				eventID, eventTurnID, eventType, parentEventID, eventStatus string
				operatorSummary, userSummary, detailsJSON, eventCreatedAt   string
				seq, atMs, durationMs                                       int64
			)
			if err := eventsRows.Scan(
				&eventID, &eventTurnID, &seq, &eventType, &atMs, &durationMs,
				&parentEventID, &eventStatus, &operatorSummary, &userSummary,
				&detailsJSON, &eventCreatedAt,
			); err != nil {
				return timings
			}
			switch eventType {
			case "model_attempt_finished":
				timings.ModelInferenceMs += durationMs
				// The runtime's own phase split, recorded per attempt by
				// llm.recordAttemptUsage. The attempt event is the ONLY channel that carries
				// it: the pipeline outcome does not, so without this read the benchmark has
				// model inference as one opaque number and cannot say whether the time went
				// into evaluating the prompt or into generating the answer.
				var d struct {
					PromptMs           float64 `json:"kv_prompt_ms"`
					PromptN            int     `json:"kv_prompt_n"`
					DecodeMs           float64 `json:"decode_ms"`
					DecodeN            int     `json:"decode_n"`
					DecodeTokensPerSec float64 `json:"decode_tokens_per_sec"`
				}
				if json.Unmarshal([]byte(detailsJSON), &d) == nil {
					timings.PrefillMs += d.PromptMs
					timings.PrefillTokens += d.PromptN
					timings.DecodeMs += d.DecodeMs
					timings.DecodeTokens += d.DecodeN
					// Rates do not sum. The last attempt is the one that produced the answer
					// the benchmark scores, so its rate is the one reported.
					if d.DecodeTokensPerSec > 0 {
						timings.DecodeTokensPerSec = d.DecodeTokensPerSec
					}
				}
			case "tool_call_finished":
				timings.ToolExecutionMs += durationMs
			case agent.EventContextBudgetResolved:
				var d agent.ContextBudgetResolvedDetails
				if json.Unmarshal([]byte(detailsJSON), &d) == nil {
					timings.ContextWindowTokens = d.ModelContextWindow
					timings.ContextWindowSource = d.ModelContextWindowSource
					timings.InputBudgetTokens = d.InputBudget
				}
			}
		}
	}
	traceRow := db.NewRouteQueries(store).GetTraceByTurnID(ctx, turnID)
	var traceID, traceTurnID, traceChannel, stagesJSON, traceCreatedAt string
	var traceTotalMs int64
	if err := traceRow.Scan(&traceID, &traceTurnID, &traceChannel, &traceTotalMs, &stagesJSON, &traceCreatedAt); err == nil {
		var stages []trace.TraceSpan
		if json.Unmarshal([]byte(stagesJSON), &stages) == nil {
			for _, stage := range stages {
				timings.StageMs[strings.ToUpper(stage.Name)] = stage.DurationMs
			}
		}
	}
	timings.FrameworkOverheadMs = timings.TotalMs - timings.ModelInferenceMs - timings.ToolExecutionMs
	if timings.FrameworkOverheadMs < 0 {
		timings.FrameworkOverheadMs = 0
	}
	return timings
}

// PipelinePromptSender sends each exercise prompt through the pipeline with preset, which carries
// the authority of the surface that started the exercise (PresetBenchmark for the HTTP route,
// PresetBenchmarkControlSurface for the CLI and the dashboard control channel).
//
// newWorkspace, when non-nil, is called once per turn for the workspace that turn acts in
// (pipeline.Input.Workspace). The benchmark passes one so that no scored row sees a file another
// row wrote. A turn that cannot get its own workspace fails rather than run in a shared one. Nil
// keeps the pipeline's configured workspace.
func PipelinePromptSender(p pipeline.Runner, store *db.Store, agentName string, preset pipeline.Config, newWorkspace func() (string, error)) llm.ModelSender {
	var (
		seedOnce sync.Once
		seedErr  error
	)
	return func(ctx context.Context, model, content string, timeout time.Duration) (llm.PromptDispatch, error) {
		turnID := db.NewID()
		seedOnce.Do(func() {
			if store != nil {
				seedErr = db.SeedBenchmarkAgentTables(ctx, store, "default")
			}
		})
		if seedErr != nil {
			return llm.PromptDispatch{TurnID: turnID}, fmt.Errorf("seed benchmark agent tables: %w", seedErr)
		}
		var workspace string
		if newWorkspace != nil {
			ws, err := newWorkspace()
			if err != nil {
				return llm.PromptDispatch{TurnID: turnID}, fmt.Errorf("benchmark turn workspace: %w", err)
			}
			workspace = ws
		}
		callCtx, cancel := context.WithTimeout(ctx, llm.ExerciseTurnTimeout(timeout))
		defer cancel()
		callCtx = core.WithModelCallTimeout(callCtx, timeout)
		start := time.Now()
		outcome, err := pipeline.RunPipeline(callCtx, p, preset, pipeline.Input{
			Content:       content,
			TurnID:        turnID,
			AgentID:       "default",
			AgentName:     agentName,
			Platform:      "benchmark",
			ModelOverride: model,
			NoEscalate:    true,
			Workspace:     workspace,
		})
		latencyMs := time.Since(start).Milliseconds()
		// Adopt the turn id the pipeline wrote before any read, so phase timings
		// query the real turn. On failure the outcome is nil and the id travels
		// in the error (turndiag.TurnError), so err is checked first.
		if err != nil {
			if _, failedTurnID, ok := turndiag.TurnIdentity(err); ok && failedTurnID != "" {
				turnID = failedTurnID
			}
			return llm.PromptDispatch{
				LatencyMs:    latencyMs,
				TurnID:       turnID,
				PhaseTimings: ExercisePhaseTimingsFromStore(ctx, store, turnID),
			}, err
		}
		if outcome.TurnID != "" {
			turnID = outcome.TurnID
		}
		toolEvidence := TurnToolEvidenceFromStore(ctx, store, turnID)
		writtenArtifact := toolEvidence.WrittenArtifact
		if workspace != "" {
			for _, ep := range llm.ExerciseMatrix {
				if ep.Prompt != content && llm.ModelFacingPrompt(ep) != content {
					continue
				}
				if reqPath := strings.TrimSpace(ep.ScoringContract.RequiredArtifactPath); reqPath != "" {
					// Ground truth for a prompt that names an output file is the actual
					// workspace file left on disk after the turn (#273).
					if raw, readErr := os.ReadFile(filepath.Join(workspace, reqPath)); readErr == nil {
						writtenArtifact = string(raw)
					} else {
						writtenArtifact = ""
					}
				} else if ep.ScoringContract.RequireAnyWorkspaceArtifact {
					writtenArtifact = readAnyNonFixtureWorkspaceArtifact(workspace)
				}
				break
			}
		}
		return llm.PromptDispatch{
			ResponseText:     outcome.Content,
			WrittenArtifact:  writtenArtifact,
			ToolSucceeded:        toolEvidence.ToolSucceeded,
			SucceededTools:       toolEvidence.SucceededTools,
			RecallMemoryAllEmpty: toolEvidence.RecallMemoryAllEmpty,
			ToolAttempted:        toolEvidence.ToolAttempted,
			ToolOutput:       toolEvidence.ToolOutput,
			LedgerFault:      toolEvidence.LedgerFault,
			LedgerConsulted:  toolEvidence.LedgerConsulted,
			ToolFaults:       toolEvidence.Faults,
			LatencyMs:        latencyMs,
			TurnID:           turnID,
			PhaseTimings:     ExercisePhaseTimingsFromStore(ctx, store, turnID),
			ResponseRejected: outcome.ResponseRejected,
		}, nil
	}
}

func PipelineWarmupSender(p pipeline.Runner, store *db.Store, agentName string, preset pipeline.Config, newWorkspace func() (string, error)) llm.WarmupSender {
	sendPrompt := PipelinePromptSender(p, store, agentName, preset, newWorkspace)
	return func(ctx context.Context, model string, timeout time.Duration) llm.WarmupResult {
		dispatch, err := sendPrompt(ctx, model, llm.WarmupPrompt, timeout)
		res := llm.WarmupResult{LatencyMs: dispatch.LatencyMs}
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				res.TimedOut = true
			} else {
				res.Err = err
			}
		}
		return res
	}
}

// pickPrimaryArtifact chooses the single file-write that represents the model's deliverable.
// Later writes win (an edit supersedes the draft it revises), and an obvious test file loses to
// a non-test one so a model that ships tests alongside its solution is graded on the solution.
// Returns "" for no writes, leaving the grader on the chat content as before.
func pickPrimaryArtifact(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	for i := len(parts) - 1; i >= 0; i-- {
		if !looksLikeGoTestSource(parts[i]) {
			return parts[i]
		}
	}
	// Every write looked like a test: grade the newest rather than nothing.
	return parts[len(parts)-1]
}

// looksLikeGoTestSource reports whether a written file is a Go test rather than the solution.
func looksLikeGoTestSource(src string) bool {
	return strings.Contains(src, "func Test") && strings.Contains(src, "testing")
}

// readAnyNonFixtureWorkspaceArtifact returns the contents of the first non-empty
// file created in workspace that is not one of the pre-seeded ExerciseWorkspaceFixtures (#282).
func readAnyNonFixtureWorkspaceArtifact(workspace string) string {
	var found string
	_ = filepath.WalkDir(workspace, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || found != "" {
			return nil
		}
		rel, rerr := filepath.Rel(workspace, path)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if _, isFixture := llm.ExerciseWorkspaceFixtures[rel]; isFixture {
			return nil
		}
		if raw, readErr := os.ReadFile(path); readErr == nil && strings.TrimSpace(string(raw)) != "" {
			found = string(raw)
		}
		return nil
	})
	return found
}
