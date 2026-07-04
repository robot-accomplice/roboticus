//go:build windows

package security

import (
	"sync"

	"github.com/rs/zerolog/log"
)

var unsupportedSandboxWarn sync.Once

// On Windows, OS-level child-process confinement is not implemented. The prior
// Job-Object sandbox here was never wired (its assign path was dead code and
// Apply did nothing), so rather than pretend to confine, newPlatformSandbox —
// reached only when sandboxing is ENABLED — warns loudly (once) that children run
// UNCONFINED, mirroring the unsupported-platform path. (Windows Job Objects are
// used elsewhere, in internal/proc, for process-lifecycle reaping of orphaned
// sidecars; that is cleanup, not confinement.)
func newPlatformSandbox(_ SandboxConfig) Sandbox {
	unsupportedSandboxWarn.Do(func() {
		log.Warn().Msg("process sandboxing is enabled but UNSUPPORTED on Windows — child processes run UNCONFINED (OS-level confinement applies on Linux only)")
	})
	return &noopSandbox{}
}

// HandleLandlockReexec is the Landlock re-exec shim entry point. Landlock is a
// Linux-only LSM, so on Windows there is no shim and this is a no-op — it exists
// for cross-platform call sites that invoke it unconditionally at process start.
func HandleLandlockReexec() {}
