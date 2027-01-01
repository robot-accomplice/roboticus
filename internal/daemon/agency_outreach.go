// Code organization: part of package daemon. Unasked proposal messages to the operator
// (dreaming plan phase 3 item 3).
package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agency"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/textutil"
)

const (
	outreachVoiceTimeout   = 15 * time.Second
	outreachVoiceMaxTokens = 280
)

// outreachVoiceLLM is the narrow slice of the LLM service used to draft outreach in the agent's voice.
type outreachVoiceLLM interface {
	Complete(ctx context.Context, req *llm.Request) (*llm.Response, error)
}

func (d *Daemon) newOutreachSender(cur *core.Config) outreachSender {
	o := outreachSender{
		router:      d.router,
		operatorIDs: cur.Security.OperatorSenderIDs,
		outreach:    db.NewAgencyOutreachRepository(d.store),
		ideas:       db.NewAgencyBoundsRepository(d.store),
		rules:       db.NewAgencyRuleProposalsRepository(d.store),
		commitments: db.NewAgencyCommitmentRepository(d.store),
		agentName:   strings.TrimSpace(cur.Agent.Name),
		interruptCtx: func(now time.Time) agency.InterruptionContext {
			quiet, err := core.ParseQuietHours(cur.Agency.QuietHoursStart, cur.Agency.QuietHoursEnd)
			inQuiet := err == nil && quiet.Contains(now)
			_, nearby, awake, _ := d.knownUserNearbyAndAwake(context.Background())
			return agency.InterruptionContext{
				OperatorAtDesk:  nearby,
				KnownUserNearby: nearby,
				UserAwake:       awake,
				JustArrived:     nearby && awake,
				InQuietHours:    inQuiet,
				VoiceEnabled:    cur.Voice.Enabled,
			}
		},
		speakCue: func(ctx context.Context, text string) {
			d.speakListenReply(ctx, text)
		},
	}
	if d.llm != nil && strings.TrimSpace(cur.Models.Primary) != "" {
		o.voiceLLM = d.llm
		o.voiceModel = strings.TrimSpace(cur.Models.Primary)
	}
	if osCfg, err := core.LoadOsConfig(cur.Agent.Workspace, "OS.toml"); err == nil {
		o.personality = strings.TrimSpace(core.FormatOsPersonality(osCfg))
	}
	return o
}

// sendAgencyOutreach sends the operator each idea that this cycle proposed, inside the
// agency.outreach bounds. Every attempt is recorded in agency_outreach with its outcome and
// reason; a held idea stays pending and can go on a later cycle.
func (d *Daemon) sendAgencyOutreach(ctx context.Context, results []agency.EvaluationResult) {
	cur := d.currentConfig()
	if d == nil || cur == nil || d.store == nil {
		return
	}
	cfg := cur.Agency
	if !cfg.Enabled || !cfg.Outreach.Enabled {
		return
	}
	if d.router == nil {
		log.Warn().Msg("agency outreach skipped: no channel router")
		return
	}
	o := d.newOutreachSender(cur)
	now := time.Now()
	for _, r := range results {
		if r.Decision.ActionClass != agency.ActionClassProposeIdea || r.Decision.Disposition != agency.DispositionProposeOnly {
			continue
		}
		ideaID := strings.TrimPrefix(r.Decision.CandidateID, agency.InspirationCandidatePrefix)
		if err := o.send(ctx, cfg, ideaID, now); err != nil {
			log.Warn().Err(err).Str("idea_id", ideaID).Msg("agency outreach failed")
		}
	}
	o.sendPendingRuleProposals(ctx, cfg, now)
}

// outreachSender sends one idea, rule proposal, or grant request to the operator routes and records the attempt.
type outreachSender struct {
	router       noticeRouter
	operatorIDs  []string
	outreach     *db.AgencyOutreachRepository
	ideas        *db.AgencyBoundsRepository
	rules        *db.AgencyRuleProposalsRepository
	commitments  *db.AgencyCommitmentRepository
	interruptCtx func(now time.Time) agency.InterruptionContext
	speakCue     func(ctx context.Context, text string)
	voiceLLM    outreachVoiceLLM
	voiceModel  string
	agentName   string
	personality string
}

// ruleProposalOutreachLimit bounds pending conversational rule proposals inspected per cycle.
const ruleProposalOutreachLimit = 20

// sendPendingRuleProposals sends any pending conversational agency-rule proposals that have not
// been delivered yet, subject to the same agency.outreach bounds and deduplication log.
func (o outreachSender) sendPendingRuleProposals(ctx context.Context, cfg core.AgencyConfig, now time.Time) {
	if o.rules == nil {
		return
	}
	pending, err := o.rules.PendingProposals(ctx, ruleProposalOutreachLimit)
	if err != nil {
		log.Warn().Err(err).Msg("agency rule proposal outreach: pending proposals unreadable")
		return
	}
	var activeBounds []core.AgencyBound
	if o.ideas != nil {
		activeBounds, _ = o.ideas.ListBounds(ctx)
	}
	for _, p := range pending {
		if eff, ok := agency.EffectivePosture(p.ScenarioID, activeBounds); ok && eff == strings.ToLower(strings.TrimSpace(p.Posture)) {
			continue
		}
		fallback := agency.RuleProposalMessage(p.ID, p.Quote, p.ActionClass, p.Posture, p.Rationale)
		facts := ruleProposalVoiceFacts(p)
		if err := o.sendDrafted(ctx, cfg, "rule:"+p.ID, "standing rule proposal", facts, fallback, now); err != nil {
			log.Warn().Err(err).Str("rule_proposal_id", p.ID).Msg("agency rule proposal outreach failed")
		}
	}
}

func (o outreachSender) send(ctx context.Context, cfg core.AgencyConfig, ideaID string, now time.Time) error {
	idea, err := o.ideas.GetIdea(ctx, ideaID)
	if err != nil {
		return err
	}
	if idea.Status != "pending" {
		return nil
	}
	fallback := agency.OutreachMessage(idea)
	facts := ideaVoiceFacts(idea)
	return o.sendDrafted(ctx, cfg, ideaID, "proactive idea", facts, fallback, now)
}

func (o outreachSender) sendGrant(ctx context.Context, cfg core.AgencyConfig, id string, a agency.ClassAnswers, now time.Time) error {
	fallback := agency.GrantRequestMessage(id, a)
	facts := grantRequestVoiceFacts(a)
	return o.sendDrafted(ctx, cfg, "grant:"+id, "autonomy grant request", facts, fallback, now)
}

// sendDrafted checks outreach bounds before drafting in the agent's voice so held or already-sent
// items never spend an LLM call.
func (o outreachSender) sendDrafted(ctx context.Context, cfg core.AgencyConfig, key, kind, facts, fallback string, now time.Time) error {
	outreach := o.outreach
	already, err := outreach.WasSent(ctx, key)
	if err != nil {
		return err
	}
	if already {
		return nil // sent on an earlier cycle; nothing new to record
	}
	sentToday, lastSent, err := outreach.SentSince(ctx, agency.StartOfLocalDay(now))
	if err != nil {
		return err
	}

	var score *agency.InterruptionScore
	if o.commitments != nil && o.interruptCtx != nil {
		if !cfg.Enabled || !cfg.Outreach.Enabled || cfg.Paused {
			return outreach.Record(ctx, db.AgencyOutreachRow{IdeaID: key, Status: db.OutreachHeld, Reason: "agency outreach disabled or paused"})
		}
		ic := o.interruptCtx(now)
		mult := 1.0
		if outcomes, oErr := o.commitments.RecentOutcomes(ctx, kind, 20); oErr == nil {
			for _, oc := range outcomes {
				mult = agency.AdjustFeedbackMultiplier(mult, oc)
			}
		}
		ic.FeedbackMultiplier = mult
		val, urg := 0.80, 0.75
		if kind == "autonomy grant request" {
			val, urg = 0.85, 0.85
		}
		sc := agency.ScoreInterruption(val, urg, ic, agency.InterruptionThresholds{})
		score = &sc
		// Anti-burst floor: never send back-to-back within 15 minutes even on high score.
		const antiBurstFloor = 15 * time.Minute
		if !lastSent.IsZero() && now.Sub(lastSent) < antiBurstFloor {
			_ = o.commitments.RecordInitiativeEvent(ctx, core.AgencyInitiativeEvent{
				TriggerSource: kind, CommitmentID: key, ActionClass: "outreach",
				ValueScore: sc.Value, UrgencyScore: sc.Urgency, InterruptionCost: sc.Cost, NetScore: sc.Net,
				Channel: agency.ChannelSuppress, Outcome: "held", SuppressionReason: "anti_burst_15m",
			})
			return outreach.Record(ctx, db.AgencyOutreachRow{IdeaID: key, Status: db.OutreachHeld, Reason: "anti-burst floor (15m)"})
		}
		if sc.Channel == agency.ChannelSuppress || sc.Channel == agency.ChannelDigest {
			_ = o.commitments.RecordInitiativeEvent(ctx, core.AgencyInitiativeEvent{
				TriggerSource: kind, CommitmentID: key, ActionClass: "outreach",
				ValueScore: sc.Value, UrgencyScore: sc.Urgency, InterruptionCost: sc.Cost, NetScore: sc.Net,
				Channel: sc.Channel, Outcome: "held", SuppressionReason: sc.Reason,
			})
			return outreach.Record(ctx, db.AgencyOutreachRow{IdeaID: key, Status: db.OutreachHeld, Reason: sc.Reason})
		}
	} else {
		ok, why := agency.OutreachDecision(cfg, now, agency.OutreachState{SentToday: sentToday, LastSent: lastSent})
		if !ok {
			return outreach.Record(ctx, db.AgencyOutreachRow{IdeaID: key, Status: db.OutreachHeld, Reason: why})
		}
	}

	text := o.draftInVoice(ctx, kind, facts, fallback)
	platforms, sendErr := o.sendToOperatorPlatforms(ctx, cfg.Outreach.Platforms, text)
	if score != nil && score.Channel == agency.ChannelVoice && o.speakCue != nil && strings.TrimSpace(text) != "" {
		o.speakCue(ctx, firstSpokenSentence(text))
		platforms = append(platforms, "voice")
	}
	if o.commitments != nil && score != nil {
		_ = o.commitments.RecordInitiativeEvent(ctx, core.AgencyInitiativeEvent{
			TriggerSource: kind, CommitmentID: key, ActionClass: "outreach",
			ValueScore: score.Value, UrgencyScore: score.Urgency, InterruptionCost: score.Cost, NetScore: score.Net,
			Channel: score.Channel, Outcome: "surfaced",
		})
	}
	row := db.AgencyOutreachRow{IdeaID: key, Status: db.OutreachSent, Platforms: strings.Join(platforms, ","), Message: text}
	if sendErr != nil && len(platforms) == 0 {
		row.Status, row.Reason = db.OutreachFailed, sendErr.Error()
	} else if sendErr != nil {
		row.Reason = "some channels failed: " + sendErr.Error()
	}
	return outreach.Record(ctx, row)
}

func firstSpokenSentence(text string) string {
	text = strings.TrimSpace(text)
	for i, r := range text {
		if (r == '.' || r == '!' || r == '?') && i >= 12 {
			return strings.TrimSpace(text[:i+1])
		}
	}
	if len(text) > 160 {
		return strings.TrimSpace(textutil.TruncateBytes(text, 160))
	}
	return text
}

func (o outreachSender) draftInVoice(ctx context.Context, kind, facts, fallback string) string {
	if o.voiceLLM == nil || strings.TrimSpace(o.voiceModel) == "" {
		return fallback
	}
	var sys strings.Builder
	if o.agentName != "" {
		fmt.Fprintf(&sys, "You are %s messaging your operator directly in chat.\n", o.agentName)
	} else {
		sys.WriteString("You are messaging your operator directly in chat.\n")
	}
	if o.personality != "" {
		sys.WriteString("\nPersona and voice:\n")
		sys.WriteString(o.personality)
		sys.WriteString("\n")
	}
	sys.WriteString("\nWrite a short, natural, conversational message in your own first-person voice (\"I\") for this ")
	sys.WriteString(kind)
	sys.WriteString(".\nRules:\n")
	sys.WriteString("- Keep it concise (2-4 sentences) and sound like yourself, not a template or form.\n")
	sys.WriteString("- Never include slash commands (/accept, /reject, /confirm-rule, /decline-rule, /grant, /deny), hex IDs, or internal enum names (propose_idea, propose_only, queue_scheduler_job, safety_floor, etc.).\n")
	sys.WriteString("- Never use robotic headers like \"Idea:\", \"Why:\", \"Standing rule proposal:\", or \"Proposed rule:\".\n")
	sys.WriteString("- Invite the operator to simply reply in plain English.\n")
	sys.WriteString("- Output only the message text to send.\n")

	callCtx, cancel := context.WithTimeout(
		llm.WithCostSource(core.WithLLMCaller(ctx, "agency_outreach_voice"), llm.CostSourceBackground, "agency_outreach_voice"),
		outreachVoiceTimeout,
	)
	defer cancel()
	// APPROVED OFF-PIPELINE LLM CALLER: agency outreach voice drafting is a
	// bounded, non-tool, single-turn phrasing helper with a deterministic
	// plain-English fallback.
	resp, err := o.voiceLLM.Complete(callCtx, &llm.Request{
		Model:       o.voiceModel,
		MaxTokens:   outreachVoiceMaxTokens,
		NoReasoning: true,
		NoEscalate:  true,
		Messages: []llm.Message{
			{Role: "system", Content: sys.String()},
			{Role: "user", Content: facts},
		},
	})
	if err != nil || resp == nil {
		if err != nil {
			log.Warn().Err(err).Str("kind", kind).Msg("agency outreach voice drafting failed; using plain-English fallback")
		}
		return fallback
	}
	draft := strings.TrimSpace(resp.Content)
	if draft == "" || leaksOutreachInternals(draft) {
		return fallback
	}
	return draft
}

func leaksOutreachInternals(text string) bool {
	lower := strings.ToLower(text)
	for _, token := range []string{
		"/confirm-rule", "/decline-rule", "/accept ", "/reject ", "/grant ", "/deny ",
		"propose_idea", "propose_only", "queue_scheduler_job", "safety_floor",
		"proactive_ideas", "booking_cancelled", "background_diagnosis", "memory_summaries",
		"financial_or_sensitive",
	} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

func ideaVoiceFacts(idea core.AgencyInspirationRow) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Idea: %s\n", strings.TrimSpace(idea.Title))
	if r := strings.TrimSpace(idea.Rationale); r != "" {
		fmt.Fprintf(&b, "Context: %s\n", r)
	}
	if n := strings.TrimSpace(idea.NextStep); n != "" {
		fmt.Fprintf(&b, "Suggested next step: %s\n", n)
	}
	if len(idea.EvidenceRefs) > 0 {
		fmt.Fprintf(&b, "Memory notes supporting this: %d\n", len(idea.EvidenceRefs))
	}
	return b.String()
}

func ruleProposalVoiceFacts(p db.AgencyRuleProposal) string {
	scenarioLabel := strings.ReplaceAll(strings.TrimSpace(p.ActionClass), "_", " ")
	postureLabel := agency.HumanizePosture(p.Posture)
	if sc, ok := agency.ScenarioByID(p.ScenarioID); ok {
		scenarioLabel = sc.Title
		postureLabel = agency.OptionLabel(sc, p.Posture)
	} else if sc, ok := agency.ScenarioByActionClass(p.ActionClass); ok {
		scenarioLabel = sc.Title
		postureLabel = agency.OptionLabel(sc, p.Posture)
	}
	var b strings.Builder
	if q := strings.TrimSpace(p.Quote); q != "" {
		fmt.Fprintf(&b, "What the operator said earlier: %q\n", q)
	}
	fmt.Fprintf(&b, "Topic: %s\n", scenarioLabel)
	fmt.Fprintf(&b, "Proposed standing behavior: %s\n", postureLabel)
	if r := strings.TrimSpace(p.Rationale); r != "" {
		fmt.Fprintf(&b, "Reason: %s\n", r)
	}
	return b.String()
}

func grantRequestVoiceFacts(a agency.ClassAnswers) string {
	label := strings.ReplaceAll(strings.TrimSpace(a.ActionClass), "_", " ")
	if sc, ok := agency.ScenarioByActionClass(a.ActionClass); ok {
		label = strings.ToLower(sc.Title)
	}
	return fmt.Sprintf("Task category: %s\nRecent record: operator confirmed %d of the last %d tasks.\n"+
		"Question: ask whether I may handle these on my own going forward (sensitive actions involving money, credentials, deletions, or private data will still ask first).",
		label, a.Confirmed, a.Confirmed+a.Declined)
}

// sendToOperatorPlatforms sends text to every operator route on an allowed platform (empty =
// all). It returns the platforms that took the message.
func (o outreachSender) sendToOperatorPlatforms(ctx context.Context, allowed []string, text string) ([]string, error) {
	routes := approvalNotifier{router: o.router, operatorIDs: o.operatorIDs}.operatorRoutes()
	var sent []string
	var errs []error
	for _, r := range routes {
		if len(allowed) > 0 && !containsFold(allowed, r.platform) {
			continue
		}
		sendCtx, cancel := context.WithTimeout(ctx, approvalNoticeTimeout)
		err := o.router.SendTo(sendCtx, r.platform, channel.FormattedOutbound(r.platform, r.id, text))
		cancel()
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r.platform, err))
			continue
		}
		sent = append(sent, r.platform)
	}
	if len(sent) == 0 && len(errs) == 0 {
		return nil, errors.New("no operator route on an allowed platform (security.operator_sender_ids, agency.outreach.platforms)")
	}
	return sent, errors.Join(errs...)
}

func containsFold(list []string, v string) bool {
	for _, s := range list {
		if strings.EqualFold(strings.TrimSpace(s), v) {
			return true
		}
	}
	return false
}
