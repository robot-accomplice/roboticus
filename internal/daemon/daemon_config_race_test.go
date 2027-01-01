package daemon

import (
	"context"
	"sync"
	"testing"

	"roboticus/internal/api"
	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

func TestApplyAgencyRuntimeConfig_ConcurrentReadersHaveNoRace(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Agency.Enabled = false
	holder := core.NewConfigHolder(&cfg)
	store := testutil.TempStore(t)
	runtimeCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d := &Daemon{
		cfg:        &cfg,
		cfgHolder:  holder,
		store:      store,
		eventBus:   api.NewEventBus(16),
		runtimeCtx: runtimeCtx,
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 12; i++ {
			next := cfg.Agency
			next.Enabled = false // keep loop off so we stress config publication deterministically
			next.CadenceMinutes = 15 + i
			next.MaxConcurrentTasks = 1 + (i % 3)
			if _, err := d.applyAgencyRuntimeConfig(context.Background(), next); err != nil {
				t.Errorf("applyAgencyRuntimeConfig %d: %v", i, err)
				return
			}
		}
	}()

	for r := 0; r < 6; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				_ = d.agencyEvaluationEnabled()
				_ = d.agencyCadenceInterval()
				_ = d.agencyExecutionLimit()
				_ = d.agencyAgentName()
				_ = d.agencyPrimaryRouteUsesCloud()
				snap := d.currentConfig()
				if snap == nil {
					t.Errorf("currentConfig returned nil")
					return
				}
				_ = snap.Agency.CadenceMinutes
			}
		}()
	}

	wg.Wait()

	if cfg.Agency.CadenceMinutes == 26 {
		t.Fatal("boot-time cfg struct was mutated in place")
	}
	if cur := d.currentConfig(); cur == nil || cur.Agency.CadenceMinutes != 26 {
		t.Fatalf("latest snapshot cadence = %#v, want 26", cur)
	}
}
