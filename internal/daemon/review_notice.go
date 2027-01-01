// Code organization: part of package daemon. The memory review notice (dreaming plan F6).
package daemon

import (
	"context"
	"errors"
	"fmt"

	"github.com/rs/zerolog/log"

	"roboticus/internal/channel"
	"roboticus/internal/pipeline"
)

// reviewNotice tells every reachable operator, once, that memory candidates wait for review. Idle
// curation calls it and records the candidates as announced only when it returns nil, so a notice
// that reached nobody is sent again by a later run.
//
// It uses the operator routes of the approval notice: the operator, never a requester, decides
// held memory, and the same configuration names who that is.
func (d *Daemon) reviewNotice(ctx context.Context, text string) error {
	if d.router == nil {
		return errors.New("no channel router")
	}
	routes := approvalNotifier{router: d.router, operatorIDs: d.cfg.Security.OperatorSenderIDs}.operatorRoutes()
	if len(routes) == 0 {
		return errors.New("no id in security.operator_sender_ids names a registered channel")
	}
	var errs []error
	sent := 0
	for _, r := range routes {
		sendCtx, cancel := context.WithTimeout(ctx, approvalNoticeTimeout)
		err := d.router.SendTo(sendCtx, r.platform, channel.FormattedOutbound(r.platform, r.id, text))
		cancel()
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r.platform, err))
			continue
		}
		sent++
		log.Info().Str("platform", r.platform).Str("recipient", r.id).Msg("memory review notice sent")
	}
	if sent == 0 {
		return errors.Join(errs...)
	}
	return nil
}

// consolidationOpts wires all daemon-owned memory curation dependencies and settings into one
// ConsolidationOpts struct for the consolidation heartbeat.
func (d *Daemon) consolidationOpts(ctx context.Context) pipeline.ConsolidationOpts {
	return pipeline.ConsolidationOpts{
		EmbedClient:            d.embedClient,
		LLMService:             d.llm,
		EmbeddingBackfillBatch: d.cfg.Memory.EmbeddingBackfillBatch,
		SyncVectorIndex:        d.vectorIndexSync(),
		Retention:              &d.cfg.Memory.Retention,
		FactExtraction:         d.cfg.Memory.FactExtraction,
		EpisodeSummary:         d.cfg.Memory.EpisodeSummary,
		PrincipalNames:         d.cfg.Memory.PrincipalNames,
		FactDurability:         d.cfg.Memory.FactDurability,
		CorrectionCapture:      d.cfg.Memory.CorrectionCapture,
		PrincipalScope:         func(scope string) bool { return d.scopeIsOperator(ctx, scope) },
		SourceExtraction:       d.cfg.Memory.SourceExtraction,
		Inspiration:            d.cfg.Memory.Inspiration,
		Review:                 d.cfg.Memory.Review,
		Curation:               d.cfg.Memory.Curation,
		ReviewNotice:           d.reviewNotice,
	}
}
