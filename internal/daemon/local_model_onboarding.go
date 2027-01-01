package daemon

import (
	"context"
	"fmt"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
	hostsampler "roboticus/internal/hostresources/sampler"
	"roboticus/internal/llm"
)

// localModelNudgeKey is the once-only runtime_settings flag that records that the
// proactive local-model upgrade nudge has been shown, so it fires once rather than
// nagging every turn.
const localModelNudgeKey = "local_model_onboarding_nudged"

// localModelOnboardingGuidance returns one-time prompt guidance steering the agent
// to proactively offer a hardware-suitable local model, or "" when no nudge is due.
// It fires at most once: the cheap flag is checked first so that after the nudge has
// been shown the per-turn cost is a single key lookup (no config load or hardware
// sample). When it emits, it sets the flag so the next turn stays quiet. The agent
// the floor model can serve is small and weak at tool use; that is an inherent limit
// of running solely on minimal hardware, not something the nudge tries to paper over.
func localModelOnboardingGuidance(ctx context.Context, store *db.Store) string {
	if store == nil {
		return ""
	}
	rq := db.NewRouteQueries(store)
	if runtimeSettingTrue(ctx, rq, localModelNudgeKey) {
		return ""
	}
	// Seeding is the right call here and safe: a genuine first run has no config yet, and the
	// nudge ("you have no local model set up") is exactly what that user should see. This path
	// only READS -- it never writes cfg back -- so defaults cannot leak onto a real config.
	cfg, err := core.LoadConfigOrSeed(core.ConfigFilePath())
	if err != nil {
		return ""
	}
	spec, enabled := llm.EffectiveChatHost(&cfg)
	onFloor := enabled && spec.SHA256 == llm.FloorChatModel().GGUF.SHA256
	totalRAM := hostsampler.Sample(ctx).MemoryTotalBytes

	guidance := localModelNudgeGuidance(enabled, onFloor, totalRAM)
	if guidance == "" {
		return ""
	}
	// Fire once: record that the nudge has been shown. A write failure is non-fatal
	// (worst case it shows again next turn), so it is logged-by-omission, not an error.
	_ = rq.UpsertRuntimeSetting(ctx, localModelNudgeKey, "1")
	return guidance
}

// localModelNudgeGuidance is the pure decision: it returns upgrade guidance only
// when the bundled chat host is enabled AND still on the floor bootstrap model AND
// the detected RAM supports a strictly better catalog model. Undetected RAM
// (totalRAM == 0) selects the floor, so it correctly produces no nudge.
func localModelNudgeGuidance(hostEnabled, onFloor bool, totalRAMBytes uint64) string {
	if !hostEnabled || !onFloor {
		return ""
	}
	// Default to the SHARED profile: this nudge fires on machines the user also uses
	// for other work, so reserve headroom rather than suggest a model that swaps under
	// a live app pile (a 14B "fit" a 32GB box but swapped; SHARED suggests the 7B). The
	// setup wizard can select DEDICATED for a headless box.
	best := llm.SelectChatModelContended(totalRAMBytes, llm.HostProfileShared)
	if best.ID == llm.FloorChatModel().ID {
		return "" // nothing better fits this hardware
	}
	return fmt.Sprintf(
		"You are currently running the small bootstrap local chat model. This machine has about "+
			"%.0fGB RAM and can run a more capable local model: %s. Briefly and proactively let the "+
			"user know this, and offer to switch with the set_local_model tool (id %q). Raise it once; "+
			"if the user is not interested, do not bring it up again.",
		float64(totalRAMBytes)/(1<<30), best.Label, best.ID)
}

// runtimeSettingTrue reports whether a runtime_settings flag is set to a truthy
// value. A missing row (sql.ErrNoRows) or any read error reads as false.
func runtimeSettingTrue(ctx context.Context, rq *db.RouteQueries, key string) bool {
	var v string
	if err := rq.GetRuntimeSetting(ctx, key).Scan(&v); err != nil {
		return false
	}
	v = strings.TrimSpace(v)
	return v == "1" || strings.EqualFold(v, "true")
}
