package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
)

const (
	phaseAgencyRulesName      = "agency_rule_extraction"
	agencyRuleMessagesPerRun  = 10
	agencyRulePromptMaxTokens = 256
	agencyRuleQuoteMaxRunes   = 400
	agencyRuleMessageMaxRunes = 1500
)

// ParsedAgencyRule is one standing agency/autonomy rule decoded from a principal message.
type ParsedAgencyRule struct {
	ScenarioID string `json:"scenario_id"`
	Posture    string `json:"posture"`
	Rationale  string `json:"rationale"`
}

// BuildAgencyRuleExtractionPrompt builds the system prompt directly from the canonical
// Decision C scenarios so conversational rule extraction cannot drift from the questionnaire.
func BuildAgencyRuleExtractionPrompt() string {
	var b strings.Builder
	b.WriteString("You are checking whether a principal's message states a standing agency or autonomy rule for future behavior.\n")
	b.WriteString("Only extract a rule when the message states an explicit, standing preference about what the assistant may do alone, must ask before doing, may only propose, or must never do.\n")
	b.WriteString("Normal questions, one-off requests, and factual statements are NOT standing rules; return {\"rule\": null} for them.\n")
	b.WriteString("If the message grants or restricts a permission outside the allowed scenarios listed below (for example reviewing a knowledge vault, editing code, or using a specific tool), return {\"rule\": null}. Never force an out-of-scope permission into the nearest scenario.\n")
	b.WriteString("Allowed scenarios and postures:\n")
	for _, sc := range agency.DefaultQuestionnaireScenarios() {
		opts := make([]string, 0, len(sc.Options))
		for _, opt := range sc.Options {
			opts = append(opts, fmt.Sprintf("%s (%s)", opt.Posture, opt.Label))
		}
		fmt.Fprintf(&b, "- scenario_id=%q action_class=%q (%s): %s | allowed_postures=[%s]\n",
			sc.ID, sc.ActionClass, sc.Title, sc.Prompt, strings.Join(opts, "; "))
	}
	b.WriteString("Respond with JSON only:\n")
	b.WriteString(`{"rule":{"scenario_id":"...","posture":"...","rationale":"short quote-grounded reason"}} or {"rule":null}`)
	return b.String()
}

// ParseAgencyRuleReply decodes the model's JSON reply for conversational agency-rule extraction.
// ok=false means the reply was malformed JSON; rule=nil with ok=true means no rule was stated.
func ParseAgencyRuleReply(raw string) (rule *ParsedAgencyRule, ok bool) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil, false
	}
	if strings.HasPrefix(text, "```") {
		if idx := strings.Index(text, "\n"); idx >= 0 {
			text = text[idx+1:]
		}
		text = strings.TrimSuffix(strings.TrimSpace(text), "```")
		text = strings.TrimSpace(text)
	}
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return nil, false
	}
	var wrapper struct {
		Rule *ParsedAgencyRule `json:"rule"`
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), &wrapper); err != nil {
		return nil, false
	}
	if wrapper.Rule == nil {
		return nil, true
	}
	wrapper.Rule.ScenarioID = strings.TrimSpace(wrapper.Rule.ScenarioID)
	wrapper.Rule.Posture = strings.ToLower(strings.TrimSpace(wrapper.Rule.Posture))
	wrapper.Rule.Rationale = strings.TrimSpace(wrapper.Rule.Rationale)
	if wrapper.Rule.ScenarioID == "" || wrapper.Rule.Posture == "" {
		return nil, true
	}
	return wrapper.Rule, true
}

// phaseAgencyRuleExtraction scans recent principal messages while idle and records candidate
// conversational agency rules as pending proposals. Nothing is written to agency_bounds until
// the principal explicitly confirms the proposal.
func (p *ConsolidationPipeline) phaseAgencyRuleExtraction(ctx context.Context, store *db.Store) int {
	if store == nil || p.FactExtractor == nil {
		notePhase(ctx, phaseAgencyRulesName, 0, "no model extractor configured")
		return 0
	}
	if p.turnBusy() {
		notePhase(ctx, phaseAgencyRulesName, 0, "skipped: turn in flight")
		return 0
	}
	repo := db.NewAgencyRuleProposalsRepository(store)
	candidates, err := repo.PendingMessages(ctx, agencyRuleMessagesPerRun)
	if err != nil {
		log.Warn().Err(err).Msg("agency rule extraction: load pending messages failed")
		notePhase(ctx, phaseAgencyRulesName, 0, "load pending messages failed: "+err.Error())
		return 0
	}
	if len(candidates) == 0 {
		notePhase(ctx, phaseAgencyRulesName, 0, "no pending principal messages")
		return 0
	}

	activeBounds, berr := db.NewAgencyBoundsRepository(store).ListBounds(ctx)
	if berr != nil {
		log.Warn().Err(berr).Msg("agency rule extraction: load active bounds failed; continuing with scenario defaults")
	}

	sysPrompt := BuildAgencyRuleExtractionPrompt()
	written := 0
	for _, cand := range candidates {
		if p.turnBusy() {
			break
		}
		inserted, yielded := p.extractAgencyRuleCandidate(ctx, repo, activeBounds, sysPrompt, cand)
		if yielded {
			break
		}
		written += inserted
	}
	notePhase(ctx, phaseAgencyRulesName, len(candidates), "")
	return written
}

func (p *ConsolidationPipeline) extractAgencyRuleCandidate(
	ctx context.Context,
	repo *db.AgencyRuleProposalsRepository,
	activeBounds []core.AgencyBound,
	sysPrompt string,
	cand db.RuleExtractionCandidate,
) (int, bool) {
	var call FactCall
	var callErr error
	start := time.Now()
	userMsg := safeUTF8Truncate(strings.TrimSpace(cand.Content), agencyRuleMessageMaxRunes)
	byTurn := p.yieldingCall(ctx, p.FactExtraction.TurnPoll, func(reqCtx context.Context) {
		bgCtx := llm.WithCostSource(reqCtx, "background", "memory_agency_rules")
		call, callErr = p.FactExtractor.ExtractFacts(bgCtx, FactRequest{
			System:    sysPrompt,
			User:      userMsg,
			MaxTokens: agencyRulePromptMaxTokens,
			Caller:    "memory_agency_rules",
		})
	})
	if byTurn {
		return 0, true
	}
	logRow := db.AgencyRuleExtractionLogRow{
		MessageID:  cand.MessageID,
		SessionID:  cand.SessionID,
		Model:      call.Model,
		DurationMS: time.Since(start).Milliseconds(),
	}
	written := recordAgencyRuleReply(ctx, repo, activeBounds, cand, call, callErr, &logRow)
	if rerr := repo.RecordExtraction(ctx, logRow); rerr != nil {
		log.Warn().Err(rerr).Str("message_id", cand.MessageID).Msg("agency rule extraction: record log failed")
	}
	return written, false
}

func recordAgencyRuleReply(
	ctx context.Context,
	repo *db.AgencyRuleProposalsRepository,
	activeBounds []core.AgencyBound,
	cand db.RuleExtractionCandidate,
	call FactCall,
	callErr error,
	logRow *db.AgencyRuleExtractionLogRow,
) int {
	if callErr != nil {
		logRow.Status = "error"
		logRow.Error = callErr.Error()
		return 0
	}
	parsed, ok := ParseAgencyRuleReply(call.Response)
	if !ok {
		logRow.Status = "unparsed"
		return 0
	}
	if parsed == nil {
		logRow.Status = "none"
		return 0
	}
	bounds, verr := agency.BoundsFromAnswers(map[string]string{parsed.ScenarioID: parsed.Posture}, agency.BoundSourceConversation)
	if verr != nil || len(bounds) == 0 {
		logRow.Status = "rejected_policy"
		if verr != nil {
			logRow.Error = verr.Error()
		}
		return 0
	}
	if eff, hasEff := agency.EffectivePosture(bounds[0].ScenarioID, activeBounds); hasEff && eff == bounds[0].Posture {
		logRow.Status = "noop"
		return 0
	}
	inserted, ierr := repo.InsertProposal(ctx, db.AgencyRuleProposal{
		MessageID:   cand.MessageID,
		SessionID:   cand.SessionID,
		Quote:       safeUTF8Truncate(strings.Join(strings.Fields(cand.Content), " "), agencyRuleQuoteMaxRunes),
		ScenarioID:  bounds[0].ScenarioID,
		ActionClass: bounds[0].ActionClass,
		Posture:     bounds[0].Posture,
		Rationale:   parsed.Rationale,
	})
	if ierr != nil {
		logRow.Status = "error"
		logRow.Error = ierr.Error()
		return 0
	}
	logRow.Status = "ok"
	if inserted {
		logRow.ProposalsWritten = 1
		return 1
	}
	return 0
}
