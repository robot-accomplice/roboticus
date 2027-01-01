package pipeline

import (
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/turndiag"
)

// The local-speed timeout message must describe the machine it is shown on (KOP-190 (#438)).
//
// It previously asserted "The bundled local model runs on CPU today" unconditionally and
// advised "enabling GPU offload for the bundled model". On macOS the bundled binary embeds
// Metal, so the daemon publishes backend "metal": the claim was false, and the remedy was
// to switch on something already on. Users saw it 18 times in one v1.7.0 gate run, at the
// moment they were least patient with a slow turn.

// timeoutDegradedTurn builds the exact event shape timeoutOnlyDegradation recognises: a
// fallback triggered by provider_timeout and nothing else, which is what routes the
// presenter into the local-speed branch.
func timeoutDegradedTurn() FailurePresentationInput {
	return FailurePresentationInput{
		Err: core.NewError(core.ErrLLM, "empty response"),
		Events: []turndiag.TurnDiagnosticEvent{{
			Type:    "fallback_triggered",
			Details: map[string]any{"reason_code": "provider_timeout"},
		}},
	}
}

func presentWithBackend(t *testing.T, backend string) string {
	t.Helper()
	// The presenter reads the live backend the daemon published; set it the same way.
	svc := &llm.Service{}
	svc.SetChatHostBackend(backend)
	return PresentUserVisibleFailure(timeoutDegradedTurn())
}

// TestLocalSpeedMessage_DoesNotClaimCPUWhenGPUAccelerated is the assertion that would have
// caught the shipped defect. Metal is the macOS default, so this is the common path.
func TestLocalSpeedMessage_DoesNotClaimCPUWhenGPUAccelerated(t *testing.T) {
	for _, backend := range []string{llm.ChatHostBackendMetal, llm.ChatHostBackendVulkanGPU} {
		msg := presentWithBackend(t, backend)
		lower := strings.ToLower(msg)
		if !strings.Contains(lower, "took longer to respond") {
			t.Fatalf("backend %s: not the local-speed message, so this test is not exercising the branch it claims: %q", backend, msg)
		}
		if strings.Contains(lower, "runs on cpu") || strings.Contains(lower, "running on cpu") {
			t.Errorf("backend %s: message claims CPU on a GPU-accelerated host: %q", backend, msg)
		}
		if strings.Contains(lower, "enabling gpu offload") {
			t.Errorf("backend %s: message advises enabling offload that is already active: %q", backend, msg)
		}
		if !strings.Contains(lower, "already gpu-accelerated") {
			t.Errorf("backend %s: message does not tell the user offload is already on, leaving them to guess: %q", backend, msg)
		}
	}
}

// TestLocalSpeedMessage_StillAdvisesOffloadOnRealCPU guards the other direction. The fix
// must not lose the genuinely useful advice on hosts where offload really is off.
func TestLocalSpeedMessage_StillAdvisesOffloadOnRealCPU(t *testing.T) {
	msg := presentWithBackend(t, llm.ChatHostBackendCPU)
	lower := strings.ToLower(msg)
	if !strings.Contains(lower, "cpu") {
		t.Errorf("CPU host: message no longer names CPU as the cause: %q", msg)
	}
	if !strings.Contains(lower, "gpu offload") {
		t.Errorf("CPU host: message lost the offload remedy that IS correct here: %q", msg)
	}
}

// TestLocalSpeedMessage_AssertsNoHardwareWhenBackendUnknown pins the honest-silence rule.
// An unreported backend means we do not know, and a confident wrong claim about the user's
// machine costs more than saying nothing.
func TestLocalSpeedMessage_AssertsNoHardwareWhenBackendUnknown(t *testing.T) {
	msg := presentWithBackend(t, "")
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "runs on cpu") || strings.Contains(lower, "running on cpu") ||
		strings.Contains(lower, "gpu-accelerated") || strings.Contains(lower, "enabling gpu offload") {
		t.Errorf("unknown backend: message asserts a hardware fact it never established: %q", msg)
	}
	if !strings.Contains(lower, "faster or lighter local model") {
		t.Errorf("unknown backend: message gives no next step, which is the dead end this branch exists to avoid: %q", msg)
	}
}

// TestChatHostBackendIsGPUAccelerated_CountsMetal pins the classification that the old
// message got wrong. Metal is GPU offload even though it ships in the "CPU" binary.
func TestChatHostBackendIsGPUAccelerated_CountsMetal(t *testing.T) {
	if !llm.ChatHostBackendIsGPUAccelerated(llm.ChatHostBackendMetal) {
		t.Error("metal must count as GPU-accelerated: it is the macOS default and the exact case the CPU claim got wrong")
	}
	if !llm.ChatHostBackendIsGPUAccelerated(llm.ChatHostBackendVulkanGPU) {
		t.Error("vulkan-gpu must count as GPU-accelerated")
	}
	if llm.ChatHostBackendIsGPUAccelerated(llm.ChatHostBackendCPU) {
		t.Error("cpu must not count as GPU-accelerated, or the CPU host loses its correct advice")
	}
	if llm.ChatHostBackendIsGPUAccelerated("") {
		t.Error("an unreported backend must not be treated as GPU-accelerated")
	}
}
