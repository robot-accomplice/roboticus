package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// ── Topic Tag Derivation ────────────────────────────────────────────────────
// Matches Rust's text_overlap_score + topic tag assignment.
// Messages with >0.3 text overlap continue the same topic; otherwise, a new
// topic is assigned (incrementing tag: "topic-1", "topic-2", etc.).

// deriveTopicTag computes the topic tag for a new message by comparing it
// against recent session messages using text overlap scoring.
func (p *Pipeline) deriveTopicTag(session *Session, content string) string {
	msgs := session.Messages()
	if len(msgs) == 0 {
		return "topic-1"
	}

	// Find the current topic tag from the most recent persisted message. A
	// continuation must inherit that tag; defaulting continuations to topic-1
	// splits user/assistant pairs and destroys topic summaries.
	currentTag := "topic-1"
	for i := len(msgs) - 1; i >= 0; i-- {
		if tag := strings.TrimSpace(msgs[i].TopicTag); tag != "" {
			currentTag = tag
			break
		}
	}

	// Compare with the most recent assistant/user message content.
	lastContent := ""
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "assistant" || msgs[i].Role == "user" {
			lastContent = msgs[i].Content
			break
		}
	}
	if lastContent == "" {
		return currentTag
	}

	// Text overlap scoring (Rust: text_overlap_score).
	overlap := textOverlapScore(content, lastContent)
	if overlap > 0.3 {
		return currentTag // Continuation of same topic.
	}

	// New topic: scan DB for highest topic number and increment.
	if p.store != nil {
		var maxTag string
		row := p.store.QueryRowContext(context.Background(),
			`SELECT topic_tag FROM session_messages WHERE session_id = ? AND topic_tag IS NOT NULL
			 ORDER BY created_at DESC LIMIT 1`,
			session.ID,
		)
		if err := row.Scan(&maxTag); err == nil && strings.HasPrefix(maxTag, "topic-") {
			currentTag = maxTag
		}
	}

	// Parse topic number and increment.
	num := 1
	if _, err := parseTopicNum(currentTag); err == nil {
		num, _ = parseTopicNum(currentTag)
		num++
	}
	return topicTagFromNum(num)
}

// textOverlapScore computes the Jaccard similarity between two texts using
// word-level tokens. Returns 0.0–1.0. Matches Rust's text_overlap_score.
func textOverlapScore(a, b string) float64 {
	wordsA := tokenizeWords(a)
	wordsB := tokenizeWords(b)
	if len(wordsA) == 0 || len(wordsB) == 0 {
		return 0.0
	}

	setA := make(map[string]bool, len(wordsA))
	for _, w := range wordsA {
		setA[w] = true
	}

	intersection := 0
	setB := make(map[string]bool, len(wordsB))
	for _, w := range wordsB {
		setB[w] = true
		if setA[w] {
			intersection++
		}
	}

	union := len(setA)
	for w := range setB {
		if !setA[w] {
			union++
		}
	}
	if union == 0 {
		return 0.0
	}
	return float64(intersection) / float64(union)
}

func tokenizeWords(text string) []string {
	text = strings.ToLower(text)
	words := strings.FieldsFunc(text, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
	// Filter short words.
	var result []string
	for _, w := range words {
		if len(w) >= 3 {
			result = append(result, w)
		}
	}
	return result
}

func parseTopicNum(tag string) (int, error) {
	var n int
	_, err := parseTopicNumHelper(tag, &n)
	return n, err
}

func parseTopicNumHelper(tag string, n *int) (bool, error) {
	if !strings.HasPrefix(tag, "topic-") {
		return false, nil
	}
	num := 0
	for _, c := range tag[6:] {
		if c >= '0' && c <= '9' {
			num = num*10 + int(c-'0')
		} else {
			break
		}
	}
	*n = num
	return true, nil
}

func topicTagFromNum(n int) string {
	return fmt.Sprintf("topic-%d", n)
}

// ── Delegation Execution ────────────────────────────────────────────────────
// Matches Rust's execute_delegation: orchestrate-subagents tool execution.

// DelegationOutcome captures the result of a delegation attempt, including
// partial results that should be threaded back to inference.
// Matches Rust's DelegatedExecutionResult.
type DelegationOutcome struct {
	// Content is the delegation result text. May be empty on failure.
	Content string
	// Turns is the number of ReAct loop turns used.
	Turns int
	// Complete indicates the delegation fully satisfied the request.
	// When false, the result should be threaded back to inference as
	// an initial tool observation (Rust: tool_results_acc seeding).
	Complete bool
	// Quality holds the output quality evaluation.
	Quality QualityResult
}

// executeDelegation attempts to execute delegated subtasks through the tool
// executor. Returns the delegation outcome with threading guidance.
//
// Rust parity (H8): On failure or partial success, the delegation result is
// NOT returned directly to the user. Instead, it's threaded back into the
// inference context as an initial "orchestrate-subagents" tool observation,
// so the main agent can incorporate delegation results into its response.
func (p *Pipeline) executeDelegation(ctx context.Context, session *Session, decomp *DecompositionResult, turnID string) *DelegationOutcome {
	if p.executor == nil || decomp == nil || len(decomp.Subtasks) == 0 {
		return nil
	}

	workflowID, workflowPrompt, orchestrationErr := p.prepareDelegationWorkflow(ctx, session, decomp)
	if orchestrationErr != nil {
		log.Warn().Err(orchestrationErr).Str("session", session.ID).Msg("delegation orchestration setup failed, threading error context to inference")
		errNote := fmt.Sprintf("Delegation attempted for %d subtasks but orchestration setup failed: %s", len(decomp.Subtasks), orchestrationErr.Error())
		return &DelegationOutcome{
			Content:  errNote,
			Complete: false,
			Quality:  QualityResult{Verdict: QualityRetry, Score: 0, Reason: "delegation orchestration setup failed"},
		}
	}
	if workflowPrompt != "" {
		session.AddSystemMessage(workflowPrompt)
	}

	// Run through the standard executor (which handles tool calls including
	// orchestrate-subagents if registered).
	result, turns, err := p.executor.RunLoop(ctx, session)
	if err != nil {
		if workflowID != "" {
			_ = p.markDelegationWorkflowFailed(ctx, workflowID, err.Error())
		}
		log.Warn().Err(err).Str("session", session.ID).Msg("delegation execution failed, threading error context to inference")
		// Thread the failure context back to inference rather than silently dropping.
		errNote := fmt.Sprintf("Delegation attempted for %d subtasks but failed: %s", len(decomp.Subtasks), err.Error())
		return &DelegationOutcome{
			Content:  errNote,
			Complete: false, // Thread back to inference.
			Quality:  QualityResult{Verdict: QualityRetry, Score: 0, Reason: "delegation failed"},
		}
	}

	// Evaluate delegation output quality (Rust: evaluate_output_heuristic).
	quality := evaluateOutputQuality(result, strings.Join(decomp.Subtasks, " "))
	if quality.Verdict == QualityRetry {
		// Retry once with quality feedback.
		session.AddSystemMessage("Your previous response was incomplete: " + quality.Reason + ". Please provide a complete response.")
		retryResult, retryTurns, retryErr := p.executor.RunLoop(ctx, session)
		if retryErr == nil {
			result = retryResult
			turns += retryTurns
			quality = evaluateOutputQuality(result, strings.Join(decomp.Subtasks, " "))
		} else if workflowID != "" {
			_ = p.markDelegationWorkflowFailed(ctx, workflowID, retryErr.Error())
		}
	}

	if workflowID != "" {
		if quality.Score >= 50 {
			_ = p.markDelegationWorkflowCompleted(ctx, workflowID, result)
		} else {
			_ = p.markDelegationWorkflowThreaded(ctx, workflowID, quality.Reason)
		}
	}

	// Record delegation outcome (background).
	if p.bgWorker != nil {
		sessionID := session.ID
		subtaskCount := len(decomp.Subtasks)
		p.bgWorker.Submit("recordDelegation", func(bgCtx context.Context) {
			p.recordDelegationOutcome(bgCtx, sessionID, turnID, subtaskCount, quality)
		})
	}

	return &DelegationOutcome{
		Content:  result,
		Turns:    turns,
		Complete: quality.Score >= 50, // Rust: complete when quality passes threshold.
		Quality:  quality,
	}
}

func (p *Pipeline) prepareDelegationWorkflow(ctx context.Context, session *Session, decomp *DecompositionResult) (workflowID string, prompt string, err error) {
	if p.store == nil {
		return "", buildLegacyDelegationPrompt(decomp.Subtasks), nil
	}
	repo := db.NewSubagentOrchestrationRepository(p.store)
	spec := db.OrchestrationPlanSpec{
		WorkflowName: firstNonEmptyString("Delegated workflow"),
		Pattern:      db.OrchestrationPatternFanOut,
		RequestedBy:  strings.TrimSpace(firstNonEmptyString(session.AgentName, session.AgentID)),
		Subtasks:     make([]db.OrchestrationSubtaskSpec, 0, len(decomp.Subtasks)),
	}
	for _, subtask := range decomp.Subtasks {
		spec.Subtasks = append(spec.Subtasks, db.OrchestrationSubtaskSpec{
			Description: strings.TrimSpace(subtask),
		})
	}
	workflow, err := repo.CreateWorkflow(ctx, spec)
	if err != nil {
		return "", "", err
	}
	return workflow.WorkflowID, buildDelegationPlanPrompt(workflow), nil
}

func (p *Pipeline) markDelegationWorkflowThreaded(ctx context.Context, workflowID, summary string) error {
	if p.store == nil || workflowID == "" {
		return nil
	}
	return db.NewSubagentOrchestrationRepository(p.store).MarkThreadedToInference(ctx, workflowID, summary)
}

func (p *Pipeline) markDelegationWorkflowCompleted(ctx context.Context, workflowID, summary string) error {
	if p.store == nil || workflowID == "" {
		return nil
	}
	return db.NewSubagentOrchestrationRepository(p.store).MarkCompleted(ctx, workflowID, summarizeDelegationResult(summary))
}

func (p *Pipeline) markDelegationWorkflowFailed(ctx context.Context, workflowID, errMsg string) error {
	if p.store == nil || workflowID == "" {
		return nil
	}
	return db.NewSubagentOrchestrationRepository(p.store).MarkFailed(ctx, workflowID, errMsg)
}

func buildLegacyDelegationPrompt(subtasks []string) string {
	var sb strings.Builder
	sb.WriteString("Execute the following subtasks:\n")
	for i, st := range subtasks {
		fmt.Fprintf(&sb, "%d. %s\n", i+1, st)
	}
	return sb.String()
}

func buildDelegationPlanPrompt(workflow *db.OrchestrationWorkflow) string {
	if workflow == nil {
		return ""
	}
	payload, _ := json.Marshal(workflow)
	var sb strings.Builder
	sb.WriteString("[Delegation Plan]\n")
	sb.WriteString("The runtime has created a bounded subagent orchestration workflow.\n")
	sb.WriteString("Use the assignments below as the authoritative delegation artifact.\n")
	for i, assignment := range workflow.Assignments {
		fmt.Fprintf(&sb, "%d. %s -> %s (%s)\n",
			i+1,
			assignment.Description,
			assignment.AssignedSubagent,
			assignment.AssignmentReason,
		)
	}
	sb.WriteString("Workflow artifact JSON:\n")
	sb.WriteString(string(payload))
	return sb.String()
}

func summarizeDelegationResult(result string) string {
	result = strings.TrimSpace(result)
	if len(result) <= 240 {
		return result
	}
	return result[:237] + "..."
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// recordDelegationOutcome persists delegation metrics to the database.
func (p *Pipeline) recordDelegationOutcome(ctx context.Context, sessionID, turnID string, subtaskCount int, quality QualityResult) {
	if p.store == nil {
		return
	}
	_, err := p.store.ExecContext(ctx,
		`INSERT OR IGNORE INTO delegation_outcomes (id, session_id, turn_id, subtask_count, pattern, quality_score, created_at)
		 VALUES (?, ?, ?, ?, 'fan-out', ?, datetime('now'))`,
		db.NewID(), sessionID, turnID, subtaskCount, quality.Score,
	)
	if err != nil {
		log.Warn().Err(err).Msg("failed to record delegation outcome")
	}
}

// ── Quality Gate ────────────────────────────────────────────────────────────
// Matches Rust's evaluate_output_heuristic: checks delegation output quality.

// QualityVerdict indicates whether output is acceptable.
type QualityVerdict int

const (
	QualityPass QualityVerdict = iota
	QualityRetry
)

// QualityResult holds the output quality evaluation.
type QualityResult struct {
	Verdict QualityVerdict
	Score   int
	Reason  string
}

// evaluateOutputQuality checks delegation output for common quality issues.
// Matches Rust's 5-check heuristic with scoring.
func evaluateOutputQuality(output, taskDescription string) QualityResult {
	output = strings.TrimSpace(output)

	// Check 1: Empty or too short.
	if len(output) < 20 {
		return QualityResult{QualityRetry, 10, "response too short"}
	}

	// Check 2: Placeholder patterns.
	lower := strings.ToLower(output)
	placeholders := []string{"[insert", "[your", "lorem ipsum", "placeholder", "example here", "todo"}
	for _, p := range placeholders {
		if strings.Contains(lower, p) {
			return QualityResult{QualityRetry, 20, "contains placeholder content"}
		}
	}

	// Check 3: Hollow leads (filler without substance).
	hollowLeads := []string{"i'll help", "great question", "sure thing", "absolutely", "of course"}
	for _, h := range hollowLeads {
		if strings.HasPrefix(lower, h) && len(output) < 200 {
			return QualityResult{QualityRetry, 30, "hollow lead without substance"}
		}
	}

	// Check 4: Disproportionately short for complex task.
	taskWords := len(strings.Fields(taskDescription))
	outputWords := len(strings.Fields(output))
	if taskWords >= 15 && outputWords < 30 {
		return QualityResult{QualityRetry, 35, "output too brief for task complexity"}
	}

	// Check 5: Substantiveness scoring.
	score := 50
	if outputWords > 200 {
		score = 85
	} else if outputWords > 80 {
		score = 75
	} else if outputWords > 40 {
		score = 60
	}
	// Bonus for structured output.
	if strings.Contains(output, "\n") || strings.Contains(output, "```") ||
		strings.Contains(output, "- ") || strings.Contains(output, "1.") {
		score += 10
	}
	if score > 100 {
		score = 100
	}

	if score >= 50 {
		return QualityResult{QualityPass, score, ""}
	}
	return QualityResult{QualityRetry, score, "low substantiveness score"}
}

// ── Prefer Local Model ──────────────────────────────────────────────────────
// Matches Rust's prefer_local_model: scan fallbacks for a local provider.

func (p *Pipeline) findLocalModel() string {
	if p.llmSvc == nil {
		return ""
	}
	// Check provider status for local providers.
	for _, ps := range p.llmSvc.Status() {
		if ps.IsLocal && ps.State == 0 { // 0 = closed (healthy)
			return ps.Name
		}
	}
	return ""
}

// ── Shortcut Cost Recording ─────────────────────────────────────────────────
// Matches Rust's record_cost for shortcuts: 0 tokens, "shortcut" variant marker.

func (p *Pipeline) recordShortcutCost(ctx context.Context, turnID, sessionID, channel string) {
	if p.store == nil {
		return
	}
	if _, err := p.store.ExecContext(ctx,
		`INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost, tier, turn_id, created_at)
		 VALUES (?, 'shortcut', 'shortcut', 0, 0, 0.0, 'shortcut', ?, datetime('now'))`,
		db.NewID(), turnID,
	); err != nil {
		p.errBus.ReportIfErr(err, "pipeline", "record_shortcut_cost", core.SevWarning)
	}
}

// ── Context Checkpointing ───────────────────────────────────────────────────
// Matches Rust's periodic context checkpoint in post_turn_ingest.

const checkpointIntervalTurns = 10
const checkpointRetentionCount = 3

// maybeCheckpoint saves a context checkpoint if the turn count hits the interval.
func (p *Pipeline) maybeCheckpoint(ctx context.Context, session *Session, turnID string) {
	if p.store == nil {
		return
	}
	if !p.checkpointPolicy.Enabled {
		return
	}
	interval := p.checkpointPolicy.IntervalTurns
	if interval <= 0 {
		interval = checkpointIntervalTurns
	}

	turnCount := session.TurnCount()
	if turnCount == 0 || turnCount%interval != 0 {
		return
	}

	// Collect system messages as memory summary.
	var summaryParts []string
	for _, m := range session.Messages() {
		if m.Role == "system" {
			summaryParts = append(summaryParts, m.Content)
		}
	}
	memorySummary := strings.Join(summaryParts, "\n---\n")
	if len(memorySummary) > 2000 {
		memorySummary = memorySummary[:2000]
	}

	// Last message as digest.
	digest := ""
	msgs := session.Messages()
	if len(msgs) > 0 {
		digest = msgs[len(msgs)-1].Content
		if len(digest) > 500 {
			digest = digest[:500]
		}
	}

	// System prompt hash for versioning.
	h := sha256.Sum256([]byte(memorySummary))
	promptHash := hex.EncodeToString(h[:8])

	repo := db.NewCheckpointRepository(p.store)
	err := repo.SaveRecord(ctx, db.CheckpointRecord{
		SessionID:          session.ID,
		SystemPromptHash:   promptHash,
		MemorySummary:      memorySummary,
		ConversationDigest: digest,
		TurnCount:          turnCount,
	})
	if err != nil {
		log.Warn().Err(err).Str("session", session.ID).Int("turn", turnCount).Msg("checkpoint save failed")
		return
	}
	if _, err := repo.DeleteOld(ctx, checkpointRetentionCount); err != nil {
		log.Warn().Err(err).Str("session", session.ID).Int("turn", turnCount).Msg("checkpoint prune failed")
		return
	}
	log.Debug().
		Str("session", session.ID).
		Int("turn", turnCount).
		Int("interval", interval).
		Int("retained", checkpointRetentionCount).
		Msg("context checkpoint saved")
}
