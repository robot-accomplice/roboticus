package pipeline

import (
	"roboticus/internal/core"
	"roboticus/internal/pipeline/pathroots"
	"roboticus/internal/pipeline/tasksynth"
	"roboticus/internal/pipeline/turnsettings"
)

// ApplyHotConfig live-updates hot-reloadable pipeline settings and path roots
// from next without restarting the daemon (KOP-84). Rollback works automatically
// when ConfigWatcher re-invokes ApplyHotConfig with the previous config.
func (p *Pipeline) ApplyHotConfig(next *core.Config) {
	if p == nil || next == nil {
		return
	}
	unlock := p.settings.Lock()
	defer unlock()

	p.roots.AllowedPaths = append([]string(nil), next.Security.AllowedPaths...)
	p.roots.ObsidianVault = next.Obsidian.VaultPath

	memRetrieval := next.Memory.RetrievalSettings()
	p.settings.DelegationDisabled = !next.Agent.DelegationEnabled
	p.settings.Checkpoint = turnsettings.CheckpointPolicy{
		Enabled:       next.Context.CheckpointEnabled,
		IntervalTurns: next.Context.CheckpointIntervalTurns,
	}
	p.settings.SecurityClaim = core.ClaimSecurityConfigFromConfig(next)
	p.settings.TurnEnvelopes = next.TurnEnvelopes
	p.settings.MemoryBudget = tasksynth.RetrievalBudget{
		Tokens:                 memRetrieval.TurnBudgetTokens,
		ComplexFactor:          memRetrieval.ComplexBudgetFactor,
		LongConversationFactor: memRetrieval.LongConversationBudgetFactor,
		LongConversationTurns:  memRetrieval.LongConversationTurns,
	}
	p.settings.LessonRecall = next.Memory.CorrectionCapture.Settings()
	p.settings.ActiveContextBudget = memRetrieval.ActiveContextBudgetTokens
	p.settings.HistoryRehydrationMessages = next.Sessions.EffectiveHistoryRehydrationMessages()
}

func (p *Pipeline) currentRoots() pathroots.Roots {
	unlock := p.settings.RLock()
	defer unlock()
	r := p.roots
	r.AllowedPaths = append([]string(nil), r.AllowedPaths...)
	return r
}

func (p *Pipeline) currentSettings() turnsettings.Settings {
	unlock := p.settings.RLock()
	defer unlock()
	return p.settings
}
