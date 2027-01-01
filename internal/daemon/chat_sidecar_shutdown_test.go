package daemon

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// The WaitGroup Add-after-Wait race was fixed for the agency loop
// (TestStartAgencyLoop_SkippedWhenStopping) and for sidecar quiesce, but the chat
// sidecar's three wg.Add sites never got the same gate -- the protection was applied
// at the sites in front of the author rather than to the class, which is the exact
// shape this release's audit is named for.
//
// launchChatSidecar is reachable during shutdown via RestartChatSidecar, and a wg.Add
// that lands after Stop() has begun wg.Wait() panics the daemon on the way down.
func TestLaunchChatSidecar_SkippedWhenStopping(t *testing.T) {
	d := &Daemon{cfg: &core.Config{}}
	d.stopping.Store(true)

	d.launchChatSidecar(context.Background(), "/nonexistent/llama-server", llm.GGUFSpec{}, chatSidecarTuning{})

	d.chatSidecarMu.Lock()
	stop, done := d.chatSidecarStop, d.chatSidecarDone
	d.chatSidecarMu.Unlock()
	if stop != nil || done != nil {
		t.Fatal("launchChatSidecar registered a worker during shutdown; wg.Add can race wg.Wait and panic")
	}
}

// The GPU provisioning paths call wg.Add too, and are driven by runtime backend
// failures that can fire at any moment -- including mid-shutdown.
func TestGPUProvisionPaths_SkippedWhenStopping(t *testing.T) {
	d := &Daemon{cfg: &core.Config{}}
	d.stopping.Store(true)

	d.maybeDowngradeGPUToVulkan(llm.GPUBackendID("cuda"))

	if d.gpuProvisionInFlight.Load() {
		t.Fatal("maybeDowngradeGPUToVulkan claimed the provision slot during shutdown; its wg.Add can race wg.Wait")
	}
}
