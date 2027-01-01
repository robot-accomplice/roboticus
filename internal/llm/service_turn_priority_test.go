package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/core"
)

// Recorded 2026-12-05 on the local instance: the mechanic workspace judge sent a 6-second
// classification to Strata, a local model that serves one request at a time, every 6 seconds,
// while the Telegram turn "good morning, Duncan!" waited on the same model. Background inference
// must never take the local model from the user's turn.

const okCompletion = `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`

// priorityService serves one provider "local" whose handler holds each request until release is
// closed (or the request is cancelled). It counts the requests that reached the provider.
func priorityService(t *testing.T, isLocal bool) (svc *Service, release func(), arrived *atomic.Int32, started chan struct{}) {
	t.Helper()
	hold := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(hold) }) }
	started = make(chan struct{}, 8)
	arrived = &atomic.Int32{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only inference is held and counted. The served-window probe (GET /v1/models, KOP-201) is
		// answered at once: held, it took the start signal meant for the turn and made every call wait
		// out its 2-second timeout, so the refusal raced the test deadline under load.
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		arrived.Add(1)
		started <- struct{}{}
		select {
		case <-hold:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, okCompletion)
	}))
	t.Cleanup(ts.Close)
	t.Cleanup(release) // runs first (LIFO): a failed test must not leave a handler holding ts.Close
	client, _ := NewClientWithHTTP(&Provider{Name: "local", URL: ts.URL, Format: FormatOpenAI, IsLocal: isLocal}, ts.Client())
	svc, _ = NewService(ServiceConfig{Primary: "local/m"}, nil)
	svc.providers["local"] = client
	return svc, release, arrived, started
}

func backgroundCtx() context.Context {
	return core.WithLLMCaller(context.Background(), "mechanic_workspace_judge")
}

func turnCtx() context.Context {
	return core.WithLLMCaller(context.Background(), core.LLMCallerPipeline)
}

// request builds a distinct request per call: identical requests are merged by the service dedup,
// which would make the second call wait on the first instead of reaching the priority gate.
var requestSeq atomic.Int32

func request() *Request {
	return &Request{Model: "local/m", NoEscalate: true, Messages: []Message{{Role: "user", Content: fmt.Sprintf("x%d", requestSeq.Add(1))}}}
}

func TestTurnPriority_BackgroundCallIsRefusedWhileATurnUsesTheLocalModel(t *testing.T) {
	svc, release, arrived, started := priorityService(t, true)
	turnDone := make(chan error, 1)
	go func() {
		_, err := svc.Complete(turnCtx(), request())
		turnDone <- err
	}()
	<-started // the turn's call is on the model

	// Bounded: without the gate the background call queues behind the turn on the model, and the
	// deadline turns that wait into a failed assertion instead of a hung test.
	bg, cancel := context.WithTimeout(backgroundCtx(), 2*time.Second)
	defer cancel()
	_, err := svc.Complete(bg, request())
	if !errors.Is(err, ErrYieldedToTurn) {
		t.Fatalf("background call during a turn: err = %v, want ErrYieldedToTurn", err)
	}
	if n := arrived.Load(); n != 1 {
		t.Fatalf("%d requests reached the local model, want 1: the refused background call must never be sent", n)
	}
	release()
	if err := <-turnDone; err != nil {
		t.Fatalf("turn call: %v", err)
	}
}

func TestTurnPriority_TurnCancelsBackgroundCallInFlight(t *testing.T) {
	svc, release, _, started := priorityService(t, true)
	bgDone := make(chan error, 1)
	go func() {
		_, err := svc.Complete(backgroundCtx(), request())
		bgDone <- err
	}()
	<-started // the background call holds the model

	turnDone := make(chan error, 1)
	go func() {
		_, err := svc.Complete(turnCtx(), request())
		turnDone <- err
	}()
	select {
	case err := <-bgDone:
		if !errors.Is(err, ErrYieldedToTurn) {
			t.Fatalf("displaced background call: err = %v, want ErrYieldedToTurn", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the background call kept the local model after the turn's call started")
	}
	<-started
	release()
	if err := <-turnDone; err != nil {
		t.Fatalf("turn call: %v", err)
	}
}

// A cloud provider serves calls in parallel, so a background call there costs the turn nothing and
// must not be refused.
func TestTurnPriority_RemoteRouteIsNotGated(t *testing.T) {
	svc, release, _, started := priorityService(t, false)
	turnDone := make(chan error, 1)
	go func() {
		_, err := svc.Complete(turnCtx(), request())
		turnDone <- err
	}()
	<-started
	bgDone := make(chan error, 1)
	go func() {
		_, err := svc.Complete(backgroundCtx(), request())
		bgDone <- err
	}()
	<-started // the background call reached the remote provider
	release()
	if err := <-bgDone; err != nil {
		t.Fatalf("background call on a remote route: %v", err)
	}
	if err := <-turnDone; err != nil {
		t.Fatalf("turn call: %v", err)
	}
}
