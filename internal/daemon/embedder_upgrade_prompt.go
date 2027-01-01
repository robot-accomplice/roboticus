package daemon

import (
	"context"

	"github.com/rs/zerolog/log"

	"roboticus/internal/api"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// embedderUpgradePromptStateKey is the runtime_settings key holding the last
// roboticus version for which the built-in-embedder upgrade notice was shown.
// Keying on version is what makes the notice "once per upgrade, not once per boot":
// an operator who keeps their current setup is reminded again only when they next
// update roboticus.
const embedderUpgradePromptStateKey = "embedder_upgrade_prompt_version"

// shouldPromptEmbedderUpgrade decides whether to surface the built-in-embedder
// upgrade notice. New installs (and anyone who already adopted it) resolve to the
// bundled engine and are never prompted; an operator still on the external engine is
// prompted at most once per roboticus version. Pure for testability.
func shouldPromptEmbedderUpgrade(engine llm.EngineKind, shownForVersion, currentVersion string) bool {
	if engine == llm.EngineBundled {
		return false
	}
	return shownForVersion != currentVersion
}

// maybePromptEmbedderUpgrade surfaces a one-time, plain-language notice to operators
// still on the legacy external embedder, inviting them to switch to the built-in one
// that ships with v1.2.0. It mirrors the funding-notification convention (operator
// startup log + a dashboard event), and persists the shown-version so it is not
// repeated on every restart — the operator's three options are Enable (run the one
// printed command), Keep current (do nothing), or Ask later (it returns on the next
// upgrade). Best-effort and non-fatal: a persistence error only risks repeating the
// notice, never blocks startup.
func (d *Daemon) maybePromptEmbedderUpgrade(ctx context.Context) {
	if d == nil || d.store == nil || d.cfg == nil {
		return
	}
	rq := db.NewRouteQueries(d.store)
	var shownForVersion string
	_ = rq.GetRuntimeSetting(ctx, embedderUpgradePromptStateKey).Scan(&shownForVersion)
	if !shouldPromptEmbedderUpgrade(llm.EffectiveEmbeddingEngine(d.cfg), shownForVersion, version) {
		return
	}
	log.Warn().Msg(embedderUpgradeOperatorText())
	if d.eventBus != nil {
		d.eventBus.PublishEvent("config.embedder_upgrade", map[string]any{
			"origin":        "runtime",
			"operator_text": embedderUpgradeOperatorText(),
		})
		d.eventBus.NotifyTopicChanged(api.TopicConfig)
	}
	if err := rq.UpsertRuntimeSetting(ctx, embedderUpgradePromptStateKey, version); err != nil {
		log.Warn().Err(err).Msg("could not persist embedder-upgrade notice state; it may repeat next start")
	}
}

// embedderUpgradeOperatorText is the operator-facing copy. It is deliberately
// jargon-free (no "embedder", "sidecar", "vector", "GGUF") in the explanation; the
// only technical token is the literal config command the operator runs to switch.
func embedderUpgradeOperatorText() string {
	return "💡 Roboticus now has a built-in way to understand and search your saved memories " +
		"and past conversations. It runs privately on your own computer, with nothing to " +
		"download and no outside service. You're currently using the older external setup. " +
		"To switch to the built-in one, run:  roboticus config set memory.embedding_engine " + core.BundledRuntimeName + "  " +
		"and then restart roboticus. To keep things exactly as they are, do nothing; this is a " +
		"one-time note and won't appear again until your next update."
}
