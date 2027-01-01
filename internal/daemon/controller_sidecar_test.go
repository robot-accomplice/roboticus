package daemon

import (
	"context"
	"slices"
	"strconv"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

func TestControllerLlamaServerArgs_DefaultsAndOverrides(t *testing.T) {
	defArgs := controllerLlamaServerArgs("/models/ctrl.gguf", llm.DefaultControllerSidecarPort, nil)
	assertArgValue := func(t *testing.T, args []string, flag, want string) {
		t.Helper()
		idx := slices.Index(args, flag)
		if idx < 0 || idx+1 >= len(args) {
			t.Fatalf("missing flag %s in args %v", flag, args)
		}
		if args[idx+1] != want {
			t.Errorf("flag %s = %q, want %q", flag, args[idx+1], want)
		}
	}

	assertArgValue(t, defArgs, "--model", "/models/ctrl.gguf")
	assertArgValue(t, defArgs, "--ctx-size", strconv.Itoa(llm.DefaultControllerCtxSize))
	assertArgValue(t, defArgs, "--batch-size", strconv.Itoa(llm.DefaultControllerBatchSize))
	assertArgValue(t, defArgs, "--parallel", "1")
	assertArgValue(t, defArgs, "--host", llm.SidecarHost)
	assertArgValue(t, defArgs, "--port", strconv.Itoa(llm.DefaultControllerSidecarPort))
	if slices.Contains(defArgs, "--embedding") {
		t.Errorf("controller sidecar must not pass --embedding: %v", defArgs)
	}

	cfg := &core.Config{
		Models: core.ModelsConfig{
			Controller: core.ControllerHostConfig{
				CtxSize: 4096,
				Threads: 2,
			},
		},
	}
	overrideArgs := controllerLlamaServerArgs("/models/ctrl.gguf", 11449, cfg)
	assertArgValue(t, overrideArgs, "--ctx-size", "4096")
	assertArgValue(t, overrideArgs, "--threads", "2")
	assertArgValue(t, overrideArgs, "--port", "11449")
}

func TestStartControllerSidecar_DisabledByDefaultIsNoOp(t *testing.T) {
	d := &Daemon{cfg: &core.Config{}}
	d.startControllerSidecar(context.Background())
	if got := d.ControllerSidecarState(); got != "" {
		t.Errorf("ControllerSidecarState() = %q, want empty when disabled", got)
	}
	d.controllerSidecarMu.Lock()
	stop := d.controllerSidecarStop
	d.controllerSidecarMu.Unlock()
	if stop != nil {
		t.Errorf("expected no controller sidecar goroutine when disabled")
	}
}

func TestQuiesceBundledSidecars_StopsControllerSidecar(t *testing.T) {
	d := &Daemon{cfg: &core.Config{}}
	done := make(chan struct{})
	stopped := false
	d.controllerSidecarMu.Lock()
	d.controllerSidecarStop = func() {
		stopped = true
		close(done)
	}
	d.controllerSidecarDone = done
	d.controllerSidecarMu.Unlock()

	rec := d.QuiesceBundledSidecars(context.Background())
	if !stopped {
		t.Fatalf("expected QuiesceBundledSidecars to stop controller sidecar")
	}
	if !rec.controller {
		t.Errorf("rec.controller = false, want true")
	}
	if !slices.Contains(rec.names(), "controller") {
		t.Errorf("rec.names() = %v, want to contain controller", rec.names())
	}
}
