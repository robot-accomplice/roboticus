// chat_sidecar_provision_test.go pins the model-ready gate on the a-la-carte GPU hot-restart.
//
// WHY this gate exists (Rule 9 — encode intent): the chat GGUF is downloaded UNDER the sidecar
// context, so the async GPU provisioner must NOT call RestartChatSidecar until the model has
// finished downloading and the sidecar is serving. A real first-boot soak on an AMD host proved the
// failure: the GPU binary landed while the GGUF was still downloading, the hot-restart cancelled the
// download ("context canceled" mid-download) and relaunched the GPU binary onto an incomplete model
// that never became generation-ready, so a 90s probe timeout stranded the box on CPU. waitForChat-
// SidecarServing is the fix: it blocks the restart until ChatHostBackend is published (model present
// and serving).

package daemon

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/llm"
)

// TestWaitForChatSidecarServing_ReturnsImmediatelyWhenAlreadyServing proves the warm-boot path adds
// no latency: if the sidecar has already published a backend (model present and serving), the gate
// returns true without waiting a single poll interval.
func TestWaitForChatSidecarServing_ReturnsImmediatelyWhenAlreadyServing(t *testing.T) {
	svc := &llm.Service{}
	svc.SetChatHostBackend("cpu")
	d := &Daemon{llm: svc}

	// A context with no deadline: if the function waited on the ticker it could only return via the
	// pre-check, which is exactly what we are asserting.
	if !d.waitForChatSidecarServing(context.Background()) {
		t.Fatal("gate must return true immediately when the sidecar is already serving")
	}
}

// TestWaitForChatSidecarServing_BlocksThenUnblocksWhenServingBegins is the core race guarantee: the
// gate holds the hot-restart while the model is still downloading (backend not yet published) and
// releases it the moment the sidecar serves. Using a tiny poll interval keeps it deterministic and
// wall-clock-free (no sleep): the backend is set from another goroutine and the loop observes it.
func TestWaitForChatSidecarServing_BlocksThenUnblocksWhenServingBegins(t *testing.T) {
	orig := chatModelReadyPollInterval
	chatModelReadyPollInterval = time.Millisecond
	defer func() { chatModelReadyPollInterval = orig }()

	svc := &llm.Service{}
	d := &Daemon{llm: svc}

	// Not serving yet — publish the backend concurrently, as the CPU sidecar would once the GGUF
	// download completes and it starts serving.
	go svc.SetChatHostBackend("cpu")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !d.waitForChatSidecarServing(ctx) {
		t.Fatal("gate must unblock and return true once the sidecar begins serving")
	}
}

// TestWaitForChatSidecarServing_ReturnsFalseWhenContextDone proves the daemon-shutdown escape: if the
// model never becomes ready and the context is cancelled (daemon stopping), the gate returns false so
// the provisioner abandons the hot-restart instead of leaking a goroutine — the GPU binary is used on
// the next boot.
func TestWaitForChatSidecarServing_ReturnsFalseWhenContextDone(t *testing.T) {
	d := &Daemon{llm: &llm.Service{}} // never serves

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already done

	if d.waitForChatSidecarServing(ctx) {
		t.Fatal("gate must return false when the context is cancelled before the sidecar serves")
	}
}

// TestWaitForChatSidecarServing_NilServiceIsSafe proves the gate does not panic when the LLM service
// is not wired (defensive: publishChatBackend already nil-guards d.llm). It should treat a nil
// service as never-serving and honor the context.
func TestWaitForChatSidecarServing_NilServiceIsSafe(t *testing.T) {
	d := &Daemon{} // d.llm == nil

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if d.waitForChatSidecarServing(ctx) {
		t.Fatal("gate must return false (never panic) when the LLM service is nil")
	}
}

// TestWaitForChatSidecarServing_UnblocksWhenInitialStartFailed proves the first-boot recovery path:
// if the GGUF finished downloading and the initial CPU start failed (e.g. slow/OOM load on a large
// model), waitForChatSidecarServing must unblock so the newly provisioned GPU binary can hot-restart
// and bring the chat model online without a manual daemon restart.
func TestWaitForChatSidecarServing_UnblocksWhenInitialStartFailed(t *testing.T) {
	orig := chatModelReadyPollInterval
	chatModelReadyPollInterval = time.Millisecond
	defer func() { chatModelReadyPollInterval = orig }()

	d := &Daemon{llm: &llm.Service{}} // never serves on CPU
	go d.chatSidecarStartFailed.Store(true)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !d.waitForChatSidecarServing(ctx) {
		t.Fatal("gate must unblock when initial CPU sidecar start failed after GGUF provisioning")
	}
}
