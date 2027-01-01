package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"roboticus/internal/core"
)

func TestWebSocketControl_ConfigUpdatesConcurrentWithReadersHaveNoRace(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "roboticus.toml")
	writeDefaultConfigAtPathForWSControlTest(t, cfgPath)

	bootCfg := core.DefaultConfig()
	holder := core.NewConfigHolder(&bootCfg)
	state := &AppState{
		Config:       &bootCfg,
		ConfigHolder: holder,
		ConfigPath:   cfgPath,
	}
	srv := NewServer(context.Background(), ServerConfig{APIKey: "race-test-key"}, state)
	snapshots := BuildTopicSnapshots(state)
	deps := WSHandlerDeps{
		Config:       &bootCfg,
		ConfigHolder: holder,
		ConfigPath:   cfgPath,
	}

	payload, err := json.Marshal(ControlCommand{
		Command: controlConfigPatch,
		Patch: map[string]any{
			"request_id": "r-race",
			"models": map[string]any{
				"primary": "deepseek/deepseek-chat",
			},
		},
		ConfirmUnsafe: true,
	})
	if err != nil {
		t.Fatalf("marshal control command: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			msg := handleWebSocketControl(context.Background(), deps, payload)
			if msg.Type != "config.patch.updated" {
				t.Errorf("patch %d: type = %q, data = %#v", i, msg.Type, msg.Data)
				return
			}
		}
	}()

	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				_ = snapshots[TopicConfig]()
				_ = snapshots[TopicChannels]()
				req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
				req.Header.Set("Authorization", "Bearer race-test-key")
				rec := httptest.NewRecorder()
				srv.Handler.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Errorf("GET /api/config status = %d", rec.Code)
					return
				}
			}
		}()
	}

	wg.Wait()

	cur := holder.Current()
	if cur == nil || cur.Models.Primary != "deepseek/deepseek-chat" {
		t.Fatalf("latest snapshot primary = %#v, want deepseek/deepseek-chat", cur)
	}
	if bootCfg.Models.Primary == "deepseek/deepseek-chat" {
		t.Fatal("bootCfg was mutated in place")
	}
}
