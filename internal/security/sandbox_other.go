//go:build !windows && !linux

package security

import (
	"sync"

	"github.com/rs/zerolog/log"
)

var unsupportedSandboxWarn sync.Once

// On unsupported platforms (e.g. macOS), OS-level process confinement is a
// no-op. newPlatformSandbox is only reached when sandboxing is ENABLED, so warn
// loudly (once) that children run UNCONFINED rather than silently doing nothing —
// an operator who enabled sandboxing must know it isn't actually applied here.
func newPlatformSandbox(cfg SandboxConfig) Sandbox {
	unsupportedSandboxWarn.Do(func() {
		log.Warn().Msg("process sandboxing is enabled but UNSUPPORTED on this platform — child processes run UNCONFINED (sandboxing applies on Linux only)")
	})
	return &noopSandbox{}
}

// HandleLandlockReexec is the Landlock re-exec shim entry point. Landlock is a
// Linux-only LSM, so on other platforms there is no shim and this is a no-op —
// it exists for cross-platform call sites that invoke it unconditionally at
// process start.
func HandleLandlockReexec() {}
