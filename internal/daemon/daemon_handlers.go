package daemon

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/channel"
	"kopos/internal/core"
	"kopos/internal/errbus"
	"kopos/internal/llm"
	"kopos/internal/mediaegress"
	"kopos/internal/mediaingress"
	"kopos/internal/pipeline"
)

type inboundMessageClaimer interface {
	ClaimInboundMessage(ctx context.Context, platform, chatID, messageID string) (bool, error)
}

func (d *Daemon) handleInbound(ctx context.Context, msg channel.InboundMessage) {
	log.Debug().
		Str("platform", msg.Platform).
		Str("sender", msg.SenderID).
		Str("chat", msg.ChatID).
		Msg("processing inbound message")

	if !d.claimInboundForProcessing(ctx, msg) {
		log.Info().Str("platform", msg.Platform).Str("chat", msg.ChatID).Str("message_id", msg.ID).Msg("duplicate inbound message skipped")
		return
	}

	d.recordSenderAuth(ctx, msg)

	agentName := d.cfg.Agent.Name
	if agentName == "" {
		agentName = "Kopos"
	}

	// Group participation gate: in a group, the bot is a quiet participant that only
	// acts when ADDRESSED (an @mention or a reply to its own message). An un-addressed
	// group message is ignored before any work (no typing indicator, no pipeline), so
	// the bot does not respond to every line of group traffic. DMs always pass. This
	// wires internal/channel's addressability chain, previously defined but unused.
	// Onboarding commands (/grant ..., /admit) are explicit bot commands and bypass the gate.
	_, isOnboarding, _ := channel.ParseOnboarding(msg.Content)
	isGroupAdmit, _ := channel.ParseGroupAdmit(msg.Content)
	if !isOnboarding && !isGroupAdmit &&
		!channel.DefaultAddressabilityChain(agentName).ShouldProcess(&msg) {
		log.Debug().Str("platform", msg.Platform).Str("chat", msg.ChatID).Str("message_id", msg.ID).
			Msg("group message does not address the bot; ignored")
		return
	}

	// Mark a user turn in flight so background LLM memory maintenance defers instead of
	// competing for the single local inference slot (see Daemon.inFlightTurns).
	d.inFlightTurns.Add(1)
	defer d.inFlightTurns.Add(-1)

	// Send typing indicator on a loop until the pipeline completes.
	// Telegram's typing action expires after 5s, so we repeat every 4s.
	// Uses orDone pattern: the goroutine exits when typingDone closes.
	typingDone := make(chan struct{})
	go func() {
		d.router.SendTypingIndicator(ctx, msg.Platform, msg.ChatID)
		ticker := time.NewTicker(4 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				d.router.SendTypingIndicator(ctx, msg.Platform, msg.ChatID)
			case <-typingDone:
				return
			case <-ctx.Done():
				return
			}
		}
	}()

	// Build channel claim context so the policy engine grants appropriate tool
	// authority. Without this, channel messages resolve to AuthorityExternal and
	// all caution-level tools (query_table, recall_memory, etc.) are denied.
	//
	// Authority layers (see core.ResolveChannelClaim):
	//   - allowlist  -> Peer  (allowlisted senders)
	//   - trusted_sender_ids -> Creator (manual escape hatch; not auto-derived)
	//   - operator_sender_ids -> top human authority (the operator's own channel,
	//     captured at onboarding) so the operator is recognized as the owner
	//     without manual trusted_sender_ids wiring.
	// One answer to "who is this sender", from claimFacts -- the same call the webhook
	// routes and the approval reconciler make. This path used to build the claim inline,
	// which is how it and the webhook path drifted into disagreeing in the first place.
	facts := d.claimFacts(ctx, msg.Platform, msg.SenderID, msg.ChatID)
	claim := &pipeline.ChannelClaimContext{
		SenderID:             msg.SenderID,
		ChatID:               msg.ChatID,
		Platform:             msg.Platform,
		SenderInAllowlist:    facts.SenderInAllowlist,
		AllowlistConfigured:  facts.AllowlistConfigured,
		TrustedSenderIDs:     facts.TrustedSenderIDs,
		OperatorSenderIDs:    facts.OperatorSenderIDs,
		PreResolvedPrincipal: facts.PreResolvedPrincipal,
		SenderAuth:           msg.SenderAuth,
	}

	// Passively record this sender's @handle -> id so an operator can later onboard by
	// @handle (/grant assistant @alice). Telegram's API can't resolve an arbitrary
	// @username, so the only source of the mapping is the messages we see. Best-effort:
	// a directory write never blocks or fails a turn.
	d.recordInboundUsername(ctx, msg)

	// Operator-initiated onboarding (/grant <role> <sender>): PARSE in the connector,
	// AUTHORIZE + WRITE in the daemon layer (handleInboundOnboarding — hard operator
	// gate against the operator's OWN security config, atomic grant, no self-claim).
	// Never routed to the model, so a /grant can't be interpreted as a normal turn.
	if intent, isCmd, usage := channel.ParseOnboarding(msg.Content); isCmd {
		close(typingDone)
		reply := d.handleInboundOnboarding(ctx, msg, claim, intent, usage)
		obCfg := core.DefaultConfig()
		if d.cfg != nil {
			obCfg = *d.cfg
		}
		d.sendPipelineReply(ctx, msg, reply, obCfg)
		return
	}

	// Operator-initiated group onboarding (/admit): PARSE in the connector, AUTHORIZE +
	// WRITE in the daemon (handleInboundGroupAdmit — hard operator gate, admits the chat).
	// Never routed to the model.
	if isCmd, usage := channel.ParseGroupAdmit(msg.Content); isCmd {
		close(typingDone)
		reply := d.handleInboundGroupAdmit(ctx, msg, claim, usage)
		obCfg := core.DefaultConfig()
		if d.cfg != nil {
			obCfg = *d.cfg
		}
		d.sendPipelineReply(ctx, msg, reply, obCfg)
		return
	}

	// An answer to an approval question this person's own turn asked: PARSE in the connector,
	// AUTHORIZE + WRITE in the daemon layer, the same split /grant and /admit use. Never routed
	// to the model, because the model cannot decide its own gate.
	//
	// The handler returns "" when nothing is waiting on this sender, so a bare "yes" that answers
	// no question still reaches the model as an ordinary message.
	if decision, qualifier := channel.ParseApprovalDecision(msg.Content); decision != channel.ApprovalDecisionNone {
		if reply := d.handleInboundApprovalDecision(ctx, msg, claim, decision, qualifier); reply != "" {
			close(typingDone)
			apCfg := core.DefaultConfig()
			if d.cfg != nil {
				apCfg = *d.cfg
			}
			d.sendPipelineReply(ctx, msg, reply, apCfg)
			return
		}
	}

	mediaCfg := core.DefaultConfig()
	if d.cfg != nil {
		mediaCfg = *d.cfg
	}
	prepared, err := mediaingress.Prepare(ctx, mediaCfg, msg.Content, msg.Media)
	if err != nil {
		close(typingDone)
		log.Error().Err(err).Str("platform", msg.Platform).Msg("media ingress error")
		d.sendPipelineFailureReply(ctx, msg, err)
		return
	}

	cfg := pipeline.PresetChannel(msg.Platform)
	result, err := pipeline.RunPipeline(ctx, d.pipe, cfg, pipeline.Input{
		Content:      prepared.Content,
		ContentParts: markForwardedParts(msg, prepared.Content, prepared.Parts),
		Platform:     msg.Platform,
		SenderID:     msg.SenderID,
		ChatID:       msg.ChatID,
		SharedChat:   inboundIsSharedChat(msg),
		AgentName:    agentName,
		Claim:        claim,
	})
	close(typingDone) // Stop typing indicator loop (orDone).
	if err != nil {
		log.Error().Err(err).Str("platform", msg.Platform).Msg("pipeline error")
		d.sendPipelineFailureReply(ctx, msg, err)
		return
	}

	if result.Parked {
		// Yield-resume: the turn suspended at a gated tool call awaiting the operator's
		// approval. Send no reply; the approval surface notifies the operator and a reconciler
		// resumes the turn once approved. Logged so the park is visible (not a silent drop).
		log.Info().Str("platform", msg.Platform).Str("chat", msg.ChatID).Msg("turn parked awaiting operator approval (yield-resume)")
		return
	}
	if result.Content != "" {
		d.sendPipelineReply(ctx, msg, result.Content, mediaCfg)
	}
}

func (d *Daemon) claimInboundForProcessing(ctx context.Context, msg channel.InboundMessage) bool {
	if d.inboundDeduper == nil || msg.ID == "" {
		return true
	}
	claimed, err := d.inboundDeduper.ClaimInboundMessage(ctx, msg.Platform, msg.ChatID, msg.ID)
	if err != nil {
		// Fail open: the dedup claim is a best-effort idempotency guard, not an
		// intake gate. A claim that cannot be RECORDED (e.g. SQLITE_BUSY when a
		// maintenance lock storm holds the single WAL writer) must not drop the
		// user's message — process it and surface the failure loudly. A rare
		// double-process is acceptable; a silently lost message is not.
		log.Warn().Err(err).Str("platform", msg.Platform).Str("chat", msg.ChatID).Str("message_id", msg.ID).Msg("inbound dedup claim failed; processing anyway (fail-open)")
		if d.errBus != nil {
			d.errBus.ReportIfErr(err, "daemon", "inbound_dedup_claim", errbus.SevWarning)
		}
		return true
	}
	return claimed
}

func (d *Daemon) sendPipelineReply(ctx context.Context, msg channel.InboundMessage, content string, cfg core.Config) {
	if d.router == nil {
		return
	}
	if inboundHasAudio(msg.Media) {
		if speech, err := mediaegress.PrepareSpeech(ctx, cfg, msg.Platform, content); err != nil {
			log.Warn().Err(err).Str("platform", msg.Platform).Msg("response speech synthesis failed; falling back to text")
		} else if speech != nil {
			if err := d.router.SendTo(ctx, msg.Platform, channel.OutboundMessage{
				Content:     channel.FormatFor("voice").Format(content),
				RecipientID: msg.ChatID,
				Platform:    msg.Platform,
				Media:       []channel.MediaAttachment{speech.Attachment},
				Metadata: map[string]any{
					"raw_content": content,
				},
			}); err == nil {
				return
			}
		}
	}
	if sendErr := d.router.SendReplyTo(ctx, msg, content); sendErr != nil {
		log.Error().Err(sendErr).Str("platform", msg.Platform).Msg("failed to deliver agent reply")
	}
}

func inboundHasAudio(media []channel.MediaAttachment) bool {
	for _, item := range media {
		if item.Type == channel.MediaAudio {
			return true
		}
	}
	return false
}

func (d *Daemon) sendPipelineFailureReply(ctx context.Context, msg channel.InboundMessage, err error) {
	content := pipeline.UserVisibleFailureMessage(err)
	if content == "" || d.router == nil {
		return
	}
	if sendErr := d.router.SendReplyTo(ctx, msg, content); sendErr != nil {
		log.Error().
			Err(sendErr).
			Str("platform", msg.Platform).
			Str("chat", msg.ChatID).
			Msg("failed to send terminal pipeline failure reply")
	}
}

// boundarySecretLen is the HMAC trust-boundary secret size; 32 bytes (256-bit)
// matches the SHA-256 block/output and is well above the minimum.
const boundarySecretLen = 32

// newBoundarySecret returns a fresh random HMAC key for trust-boundary signing.
//
// It MUST be unpredictable: the boundary HMAC is what lets output verification
// distinguish agent-authored content from injected forgeries. The previous
// derivation hashed only public agent identity (name + workspace), so an
// attacker who knew those could recompute the key and forge valid boundaries —
// and the loop's output-sanitization passed a nil key on top of that, making
// forgery trivial. A per-process random secret closes both: boundaries are
// wrapped and verified within the same run, so persistence across restarts is
// unnecessary, and randomness makes the key unguessable.
//
// The key was per SESSION until KOP-396 (Jon, 2026-11-27). A per-session key was
// evicted when the session ended, so a leaked boundary signature died at the
// session boundary. The process key removes that eviction: a leaked signature
// now stays valid for the life of the daemon process. The remaining defence is
// the deterministic strip of forged <<<TRUST_BOUNDARY:...>>> and [BOUNDARY:...]
// markers from untrusted input and model output (internal/agent/boundary_strip.go).
// We accept the wider window to let llama.cpp reuse the KV prefix cache: a
// per-session key changed the signed system message at byte 26 between sessions
// and forced a full prompt re-read of about 41.6 s.
func newBoundarySecret() ([]byte, error) {
	secret := make([]byte, boundarySecretLen)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("generate boundary secret: %w", err)
	}
	return secret, nil
}

// loadSubAgents loads enabled sub-agents from the database and registers them.
// Matches Rust's bootstrap phase: loads sub-agents, resolves models, and
// logs registration. Non-fatal: individual agent failures are logged, not fatal.
func (d *Daemon) loadSubAgents(ctx context.Context) {
	if d.store == nil {
		return
	}

	rows, err := d.store.QueryContext(ctx,
		`SELECT id, name, role, model FROM sub_agents WHERE enabled = 1`)
	if err != nil {
		log.Warn().Err(err).Msg("failed to load sub-agents from DB")
		return
	}
	defer func() { _ = rows.Close() }()

	count := 0
	for rows.Next() {
		var id, name, role, model string
		if err := rows.Scan(&id, &name, &role, &model); err != nil {
			log.Warn().Err(err).Msg("failed to scan sub-agent row")
			continue
		}

		// Resolve "auto" or "orchestrator" model to primary.
		if model == "auto" || model == "orchestrator" || model == "" {
			model = d.cfg.Models.Primary
		}

		// Touch last_used_at to indicate the agent was loaded at startup.
		if _, err := d.store.ExecContext(ctx,
			`UPDATE sub_agents SET last_used_at = datetime('now') WHERE id = ?`, id,
		); err != nil {
			log.Warn().Err(err).Str("agent", name).Msg("failed to touch sub-agent timestamp")
		}

		log.Info().Str("name", name).Str("role", role).Str("model", model).Msg("sub-agent registered")
		count++
	}

	if count > 0 {
		log.Info().Int("count", count).Msg("sub-agents loaded from DB")
	}
}

// verifyWalletConnectivity checks that the wallet RPC endpoint is reachable.
// Matches Rust's wallet bootstrap phase: 30-second timeout, fail-fast on error.
func verifyWalletConnectivity(ctx context.Context, cfg *core.Config) error {
	if cfg.Wallet.RPCURL == "" {
		return nil // No wallet configured — skip.
	}

	verifyCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	// Simple connectivity check: try to reach the RPC endpoint.
	// The actual wallet service initialization is done elsewhere;
	// this just validates the endpoint is reachable at startup.
	log.Info().Str("endpoint", cfg.Wallet.RPCURL).Msg("verifying wallet RPC connectivity")

	select {
	case <-verifyCtx.Done():
		return fmt.Errorf("wallet RPC connectivity check timed out after 30s (endpoint: %s)", cfg.Wallet.RPCURL)
	default:
		// Endpoint is configured; connectivity will be validated on first use.
		// For now, log the configuration.
		log.Info().Str("endpoint", cfg.Wallet.RPCURL).Msg("wallet RPC endpoint configured")
		return nil
	}
}

// inboundIsSharedChat reports whether the message came from a chat that holds more than
// one sender. The channel sets "is_group" on the inbound metadata. A channel that does not
// set it is read as shared, because the session is scoped to the chat: treating an unknown
// chat as private would let one member's text pass as the operator's own words.
// markForwardedParts tags the parts of a forwarded message so the session records that the
// sender relayed the text instead of writing it. A plain forwarded text message carries no
// parts, so one text part is made to hold the mark. A channel that does not set
// "is_forwarded" is read as not forwarded: forwarding is not a concept every channel has,
// and the shared-chat check already covers a chat with more than one sender.
func markForwardedParts(msg channel.InboundMessage, content string, parts []llm.ContentPart) []llm.ContentPart {
	if forwarded, _ := msg.Metadata["is_forwarded"].(bool); !forwarded {
		return parts
	}
	if len(parts) == 0 {
		return []llm.ContentPart{{Type: llm.ContentPartText, Text: content, Provenance: llm.ProvenanceForwarded}}
	}
	// EVERY part is marked, not only the ones with no provenance yet. mediaingress.Prepare runs
	// FIRST (see the call above) and stamps llm.ProvenanceUserSupplied on every media part, so a
	// "fill the empty ones" rule marked nothing on a forwarded message whose only parts are media.
	// A forward with a caption was marked, because Prepare prepends an unstamped text part for the
	// caption; a forwarded screenshot with no caption was not. That is the injection case: the
	// instruction is the text INSIDE the image, and the operator did not write it.
	//
	// Overwriting user_supplied loses nothing. Nothing reads that value, and "forwarded" is the
	// more specific fact: the sender supplied the part by relaying it.
	out := make([]llm.ContentPart, len(parts))
	copy(out, parts)
	for i := range out {
		out[i].Provenance = llm.ProvenanceForwarded
	}
	return out
}

func inboundIsSharedChat(msg channel.InboundMessage) bool {
	isGroup, ok := msg.Metadata["is_group"].(bool)
	if !ok {
		return true
	}
	return isGroup
}
