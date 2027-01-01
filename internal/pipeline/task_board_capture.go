package pipeline

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/errbus"
	"roboticus/internal/llm"
)

// taskBoardChangedEvent is the WS change-notification published when a
// work-output task is captured. Its first dotted segment ("tasks") must match
// the api-layer TopicTaskBoard subscription topic so subscribed dashboards are
// notified and re-pull the board snapshot.
const taskBoardChangedEvent = "tasks.changed"

// task_board_capture.go records a "work-output" task for the Agent Task Tracking
// Board (spec: docs/plans/2026-06-09-agent-task-tracking-board.md §2/§7) whenever
// a conversation turn produced a work product — an artifact written, a state
// change, or an outbound third-party action — as opposed to a message/answer to
// the operator. The gate is the OUTPUT, not effort or step count: it keys off the
// shared agenttools.OperationClass taxonomy, not a parallel heuristic.
//
// The hook fires from finalizeStandardResponse, the normal-inference finalize
// path. Shortcut- and cache-served turns short-circuit before that point, so
// they are excluded structurally (no servedBy* flags needed). Greetings and
// acknowledgements execute no work-product tool op and so are skipped by the gate.

// workProductOperationClasses are the OperationClasses whose execution means the
// turn did something beyond replying to the operator. Read-only classes
// (inspection, *_read, task_inspection, capability_inventory) and
// OperationDelegation (the delegation act itself, whose subtasks produce the
// actual work product if any) are excluded by omission — a lookup or chat-only
// delegation reported back is just a message to the operator (KOP-64).
var workProductOperationClasses = map[agenttools.OperationClass]bool{
	agenttools.OperationArtifactWrite:  true,
	agenttools.OperationAuthorityWrite: true,
	agenttools.OperationScheduling:     true,
	agenttools.OperationExecution:      true,
	agenttools.OperationWebActuate:     true,
	agenttools.OperationDataWrite:      true,
}

// workProductOutcome describes what the turn did with respect to a work product.
// It drives the board status: a task the agent has ceased working on is terminal
// — Done (delivered, with light proof) or Failed (attempted, not delivered).
type workProductOutcome struct {
	attempted bool   // ≥1 work-product tool op ran (success OR error)
	delivered bool   // ≥1 work-product tool op SUCCEEDED
	proof     string // light proof from the successful op's output (path, send confirmation, timestamp)
	toolName  string // the delivering tool, for proof attribution
}

// turnWorkProductOutcome inspects the CURRENT turn (walked from the end back to
// the last user message — the turn boundary, so an earlier turn's op doesn't leak)
// and reports its work-product outcome. A tool result whose content is prefixed
// "Error:" (AddToolResultWithMetadata's error convention) is a failed op; an
// un-prefixed work-product op is a successful delivery whose output is the proof.
func isWorkProductToolResult(msgs []llm.Message, idx int) bool {
	if idx < 0 || idx >= len(msgs) || msgs[idx].Role != "tool" {
		return false
	}
	name := msgs[idx].Name
	opClass := agenttools.OperationClassForName(name)
	if !workProductOperationClasses[opClass] {
		return false
	}
	// A read-only diagnostic bash command (e.g. `command -v rustormy`, `ls`,
	// `git status`, `cat ...`) is an inspection lookup, not a work product (KOP-64).
	if opClass == agenttools.OperationExecution && strings.EqualFold(strings.TrimSpace(name), "bash") {
		if cmd := toolCallCommandForResult(msgs, idx); cmd != "" && isReadOnlyBashCommand(cmd) {
			return false
		}
	}
	return true
}

func toolCallCommandForResult(msgs []llm.Message, resultIdx int) string {
	callID := strings.TrimSpace(msgs[resultIdx].ToolCallID)
	for i := resultIdx - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			break
		}
		if msgs[i].Role != "assistant" {
			continue
		}
		for _, tc := range msgs[i].ToolCalls {
			if callID != "" && tc.ID != callID {
				continue
			}
			if !strings.EqualFold(strings.TrimSpace(tc.Function.Name), "bash") {
				continue
			}
			var args struct {
				Command string `json:"command"`
				Cmd     string `json:"cmd"`
			}
			if json.Unmarshal([]byte(tc.Function.Arguments), &args) == nil {
				if c := strings.TrimSpace(args.Command); c != "" {
					return c
				}
				if c := strings.TrimSpace(args.Cmd); c != "" {
					return c
				}
			}
		}
	}
	return ""
}

// isReadOnlyBashCommand reports whether cmd is a purely diagnostic/inspection
// shell invocation with no output redirection or mutating subcommand (KOP-64).
func isReadOnlyBashCommand(cmd string) bool {
	s := strings.TrimSpace(cmd)
	if s == "" {
		return false
	}
	if strings.ContainsAny(s, "><`") || strings.Contains(s, "$(") {
		return false
	}
	replacer := strings.NewReplacer("&&", "\n", "||", "\n", ";", "\n", "|", "\n")
	segments := strings.Split(replacer.Replace(s), "\n")
	seenSegment := false
	for _, seg := range segments {
		fields := strings.Fields(strings.TrimSpace(seg))
		if len(fields) == 0 {
			continue
		}
		seenSegment = true
		head := strings.ToLower(fields[0])
		for len(fields) > 1 && strings.Contains(head, "=") && !strings.HasPrefix(head, "-") {
			fields = fields[1:]
			head = strings.ToLower(fields[0])
		}
		if !isReadOnlyShellSegment(head, fields[1:]) {
			return false
		}
	}
	return seenSegment
}

var readOnlyShellHeadCommands = map[string]bool{
	"which": true, "whereis": true, "type": true,
	"ls": true, "dir": true, "tree": true, "pwd": true,
	"cat": true, "head": true, "tail": true, "less": true, "more": true,
	"wc": true, "grep": true, "egrep": true, "fgrep": true, "rg": true,
	"stat": true, "file": true, "readlink": true, "realpath": true, "dirname": true, "basename": true,
	"id": true, "whoami": true, "uname": true, "hostname": true, "date": true, "uptime": true,
	"ps": true, "pgrep": true, "df": true, "du": true, "free": true, "env": true, "printenv": true,
	"echo": true, "printf": true, "true": true, "false": true, "test": true, "[": true,
	"sort": true, "uniq": true, "cut": true, "tr": true, "awk": true, "jq": true,
	"md5": true, "md5sum": true, "sha256sum": true, "shasum": true, "diff": true, "cmp": true,
}

func isReadOnlyShellSegment(head string, args []string) bool {
	if readOnlyShellHeadCommands[head] {
		return true
	}
	switch head {
	case "command":
		return len(args) > 0 && (args[0] == "-v" || args[0] == "-V")
	case "find":
		for _, a := range args {
			if a == "-delete" || a == "-exec" || a == "-execdir" || a == "-ok" || a == "-okdir" {
				return false
			}
		}
		return true
	case "git":
		if len(args) == 0 {
			return true
		}
		switch strings.ToLower(args[0]) {
		case "status", "log", "diff", "show", "rev-parse", "describe", "ls-files", "ls-tree", "blame", "grep":
			return true
		case "branch", "tag", "remote":
			return len(args) == 1 || (len(args) == 2 && (args[1] == "-v" || args[1] == "-a" || args[1] == "--list"))
		}
		return false
	case "go", "python", "python3", "node", "npm", "cargo", "rustc":
		return len(args) == 1 && (args[0] == "version" || args[0] == "--version" || args[0] == "-v" || args[0] == "-V")
	}
	return false
}

func turnWorkProductOutcome(session *Session) workProductOutcome {
	var out workProductOutcome
	if session == nil {
		return out
	}
	msgs := session.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		role := msgs[i].Role
		if role == "user" {
			break // reached the start of the current turn
		}
		if !isWorkProductToolResult(msgs, i) {
			continue
		}
		out.attempted = true
		content := strings.TrimSpace(msgs[i].Content)
		if !strings.HasPrefix(content, "Error:") {
			out.delivered = true
			if out.proof == "" {
				out.proof = content
				out.toolName = msgs[i].Name
			}
		}
	}
	return out
}

// delegationProducedWorkProduct reports whether the delegated subtasks of the
// CURRENT turn ran at least one SUCCESSFUL work-product tool op — i.e. the
// delegation did something beyond returning a chat/text answer. It reuses the
// shared agenttools.OperationClass taxonomy (same gate as turnWorkProductOutcome)
// but EXCLUDES the OperationDelegation class itself: the orchestrate-subagents /
// compose-subagent / retry-task tools are the delegation ACT, not subtask output,
// so counting them would make every delegation a work product (circular). The
// signal reaches the completion path because delegated subtasks execute through
// executor.RunLoop on the SAME session, appending their tool messages to it.
//
// Enforces the operator's data-contract: a delegation whose only output is a chat
// message is NOT a task and must not surface on the board.
func delegationProducedWorkProduct(session *Session) bool {
	if session == nil {
		return false
	}
	msgs := session.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			break // reached the start of the current turn
		}
		if !isWorkProductToolResult(msgs, i) {
			continue
		}
		// A tool result prefixed "Error:" is a failed op (AddToolResultWithMetadata
		// convention) — an attempt, not a delivered work product.
		if strings.HasPrefix(strings.TrimSpace(msgs[i].Content), "Error:") {
			continue
		}
		return true
	}
	return false
}

const (
	workOutputTitleMaxLen = 80
	workOutputDescMaxLen  = 1000
	workOutputProofMaxLen = 200

	taskStatusDone   = "done"
	taskStatusFailed = "failed"
)

// withDeliveryProof appends a light proof of completion (the delivering tool's
// output — a file path, a send confirmation, a timestamp) to a Done task's
// description, so a Done item always carries evidence the work actually happened.
func withDeliveryProof(description, toolName, proof string) string {
	proof = strings.TrimSpace(proof)
	if proof == "" {
		return description
	}
	line := "✓ delivered via " + toolName + ": " + truncateRunes(proof, workOutputProofMaxLen)
	if strings.TrimSpace(description) == "" {
		return line
	}
	return description + "\n\n" + line
}

// deriveTaskTitleAndDescription produces the board title + description WITHOUT an
// LLM call on the hot path. The TITLE is the task — derived from the turn's user
// REQUEST — and is stable regardless of outcome: Done/Failed is carried by the
// status, and the result + proof by the description. The title must never be the
// assistant's response (the outcome), only the work that was asked for.
func deriveTaskTitleAndDescription(session *Session, result string) (title, description string) {
	title = truncateRunes(taskRequestTitle(session), workOutputTitleMaxLen)
	if title == "" {
		title = "Agent task"
	}
	return title, truncateRunes(strings.TrimSpace(result), workOutputDescMaxLen)
}

// taskRequestTitle extracts a stable task title from the turn's user request
// (the last user message). It does not depend on the outcome.
func taskRequestTitle(session *Session) string {
	if session == nil {
		return ""
	}
	msgs := session.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return cleanRequestText(msgs[i].Content)
		}
	}
	return ""
}

// cleanRequestText unwraps structured/JSON-wrapped prompts (e.g. the soak's
// {"task":"..."}) to the human ask, then takes its first line.
func cleanRequestText(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "{") {
		var m map[string]any
		if err := json.Unmarshal([]byte(s), &m); err == nil {
			for _, k := range []string{"task", "content", "prompt", "message", "text"} {
				if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
					s = strings.TrimSpace(v)
					break
				}
			}
		}
	}
	return firstLine(s)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return strings.TrimSpace(s[:idx])
	}
	return s
}

// truncateRunes trims to at most max runes (not bytes), appending an ellipsis
// when it cut, so multi-byte content is never split mid-rune.
func truncateRunes(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	if maxLen <= 1 {
		return string(r[:maxLen])
	}
	return string(r[:maxLen-1]) + "…"
}

// maybeCaptureWorkOutputTask records/updates the session's work-output task when
// the turn produced a work product. It is dispatched onto the background worker
// (off the response path); the only synchronous work is the cheap in-memory
// gate. Capture failures are swallowed to a log — the board is observational and
// must never affect the turn's outcome.
func (p *Pipeline) maybeCaptureWorkOutputTask(session *Session, result string, startedAt time.Time) {
	if p.store == nil || session == nil {
		return
	}
	outcome := turnWorkProductOutcome(session)
	if !outcome.attempted {
		return // no work-product op this turn — an answer/read-only turn, not a task
	}
	durSec := 0
	if !startedAt.IsZero() {
		if d := int(time.Since(startedAt).Seconds()); d > 0 {
			durSec = d
		}
	}
	// A captured work-output is terminal: the agent has ceased this turn's work.
	// Delivered (a work-product op succeeded) -> Done with the op's output as light
	// proof; attempted-but-not-delivered (e.g. the honest "couldn't write the
	// file") -> Failed. The title is the task (the user's request) and does not
	// change with the outcome.
	status := taskStatusFailed
	title, description := deriveTaskTitleAndDescription(session, result)
	if outcome.delivered {
		status = taskStatusDone
		description = withDeliveryProof(description, outcome.toolName, outcome.proof)
	}
	sessionID := session.ID
	// Capture the summary material SYNCHRONOUSLY — a later turn may mutate the session before the
	// background worker runs. agent (structural) names who performed the work; request + delivery feed
	// the background summary that answers "what did the agent understand it was asked to do".
	agent := strings.TrimSpace(session.AgentName)
	request := taskRequestTitle(session)
	delivery := ""
	if outcome.delivered {
		delivery = "delivered via " + outcome.toolName + ": " + truncateRunes(outcome.proof, workOutputProofMaxLen)
	}

	p.bgWorker.Submit("captureWorkOutputTask", func(bgCtx context.Context) {
		summary := p.summarizeWorkOutputTask(bgCtx, request, result, delivery)
		repo := db.NewTaskBoardRepository(p.store)
		if _, err := repo.RecordWorkOutputTask(bgCtx, sessionID, title, description, status, agent, summary, durSec); err != nil {
			p.errBus.ReportIfErr(err, "pipeline", "capture_work_output_task", errbus.SevWarning)
			return
		}
		if p.dashboard != nil {
			p.dashboard.PublishEvent(taskBoardChangedEvent, nil)
		}
	})
}

// summarizeWorkOutputTask produces the board card's structured summary as a JSON object
// {"understood","done","product","location"} via a small background LLM call, framed to capture what
// the AGENT understood its task to be (a diagnostic window, not an external re-description). It runs on
// the background worker (off the response path) and fails soft: any error or unparseable reply returns
// "" so the card falls back to the raw title/description. Kept short (MaxTokens) to bound cost.
func (p *Pipeline) summarizeWorkOutputTask(ctx context.Context, request, result, delivery string) string {
	if p.llmSvc == nil {
		return ""
	}
	prompt := "A background agent just finished a unit of work. From the material below, write a SHORT JSON object for a task-tracking card. Use exactly these keys:\n" +
		"- \"understood\": what the agent understood it was asked to do, as a concise phrase describing the WORK (not a copy of the literal prompt)\n" +
		"- \"done\": what it actually did, in one sentence\n" +
		"- \"product\": the concrete end product or artifact, if any (e.g. a filled application, a filed entry, a written file); else \"\"\n" +
		"- \"location\": where the product can be found (a URL, file path, or id); else \"\"\n" +
		"Reply with ONLY the JSON object and nothing else.\n\n" +
		"REQUEST:\n" + truncateRunes(request, 800) + "\n\nAGENT RESULT:\n" + truncateRunes(result, 1200)
	if delivery != "" {
		prompt += "\n\nDELIVERY: " + delivery
	}
	// APPROVED OFF-PIPELINE LLM CALLER: this runs on the background worker after a
	// work-output task is already recorded, never on the response path. It writes a
	// display-only board card and fails soft to "" on any error. See the off-pipeline
	// LLM caller registry in ARCHITECTURE.md.
	callCtx := llm.WithCostSource(core.WithLLMCaller(ctx, "task_board_summary"), llm.CostSourceBackground, "task_board_summary")
	resp, err := p.llmSvc.Complete(callCtx, &llm.Request{
		Messages:    []llm.Message{{Role: "user", Content: prompt}},
		MaxTokens:   300,
		NoReasoning: true,
		NoEscalate:  true,
	})
	if err != nil || resp == nil {
		return ""
	}
	js := extractFirstJSONObject(resp.Content)
	if js == "" {
		return ""
	}
	var probe map[string]any
	if json.Unmarshal([]byte(js), &probe) != nil {
		return "" // not valid JSON — fall back to title/description in the UI
	}
	return js
}

// extractFirstJSONObject returns the first balanced {...} object substring in s, tolerating models
// that wrap the JSON in prose or a markdown fence. Returns "" if no balanced object is found.
func extractFirstJSONObject(s string) string {
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return ""
	}
	depth := 0
	for i := start; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1]
			}
		}
	}
	return ""
}
