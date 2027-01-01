package pipeline

import (
	"context"
	"sync"
	"testing"
	"time"

	"roboticus/internal/pipeline/guards"
	"roboticus/internal/testutil"
)

type concurrencyProbeExecutor struct {
	delay time.Duration
	gate  chan struct{}

	mu         sync.Mutex
	active     int
	maxActive  int
	callNumber int
}

func (e *concurrencyProbeExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	e.mu.Lock()
	e.active++
	if e.active > e.maxActive {
		e.maxActive = e.active
	}
	e.callNumber++
	callNumber := e.callNumber
	e.mu.Unlock()

	if e.gate != nil {
		<-e.gate
	} else {
		time.Sleep(e.delay)
	}
	content := "serialized response"
	session.AddAssistantMessage(content, nil)

	e.mu.Lock()
	e.active--
	e.mu.Unlock()
	return content, callNumber, nil
}

func (e *concurrencyProbeExecutor) maxConcurrent() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.maxActive
}

func (e *concurrencyProbeExecutor) waitForMaxConcurrent(want int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if e.maxConcurrent() >= want {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return e.maxConcurrent() >= want
}

func TestPipelineSerializesSameChannelScope(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &concurrencyProbeExecutor{delay: 50 * time.Millisecond}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		BGWorker: testutil.BGWorker(t, 4),
	})
	cfg := PresetChannel("telegram")
	cfg.GuardSet = guards.GuardSetNone

	run := func(content string) error {
		_, err := RunPipeline(context.Background(), pipe, cfg, Input{
			Content:  content,
			AgentID:  "duncan",
			Platform: "telegram",
			ChatID:   "chat-1",
		})
		return err
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, content := range []string{"first same-chat message", "second same-chat message"} {
		wg.Add(1)
		go func(content string) {
			defer wg.Done()
			errs <- run(content)
		}(content)
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("RunPipeline: %v", err)
		}
	}
	if got := exec.maxConcurrent(); got != 1 {
		t.Fatalf("same channel scope ran %d concurrent executor calls, want 1", got)
	}

	var sessions int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM sessions WHERE agent_id = 'duncan' AND scope_key = 'telegram:chat-1'`,
	).Scan(&sessions); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if sessions != 1 {
		t.Fatalf("same channel scope created %d active sessions, want 1", sessions)
	}
}

func TestPipelineDoesNotSerializeDifferentChannelScopes(t *testing.T) {
	store := testutil.TempStore(t)
	gate := make(chan struct{})
	exec := &concurrencyProbeExecutor{gate: gate}
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		BGWorker: testutil.BGWorker(t, 4),
	})
	cfg := PresetChannel("telegram")
	cfg.GuardSet = guards.GuardSetNone

	var wg sync.WaitGroup
	for _, chatID := range []string{"chat-1", "chat-2"} {
		wg.Add(1)
		go func(chatID string) {
			defer wg.Done()
			_, err := RunPipeline(context.Background(), pipe, cfg, Input{
				Content:  "different scope " + chatID,
				AgentID:  "duncan",
				Platform: "telegram",
				ChatID:   chatID,
			})
			if err != nil {
				t.Errorf("RunPipeline[%s]: %v", chatID, err)
			}
		}(chatID)
	}
	// Generous budget: both goroutines block in the executor on <-gate, so they
	// accumulate to 2 concurrent given enough wall-clock; a tight 1s budget
	// flaked on loaded/Windows CI runners where both hadn't yet reached the gate.
	// A longer deadline does not weaken the assertion (the gate stays closed
	// until after this returns) — it only tolerates slow ramp-up.
	concurrent := exec.waitForMaxConcurrent(2, 10*time.Second)
	close(gate)
	wg.Wait()

	if got := exec.maxConcurrent(); !concurrent || got < 2 {
		t.Fatalf("different channel scopes max concurrency = %d, want >= 2", got)
	}
}
