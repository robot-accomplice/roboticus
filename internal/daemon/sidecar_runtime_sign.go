package daemon

import (
	"path/filepath"

	"github.com/rs/zerolog/log"

	"roboticus/internal/llm"
)

// ensureBundledRuntimeSigned self-heals the bundled llama.cpp runtime on macOS
// before a sidecar is spawned: it ad-hoc re-signs the runtime binaries+dylibs in
// binPath's directory so a runtime-INVALID code signature can never SIGKILL
// llama-server at exec ("Code Signature Invalid" / "Taskgated Invalid Signature" —
// the v1.5.0 prod incident where both bundled sidecars were killed on launch).
//
// The re-sign is UNCONDITIONAL, not verify-gated: `codesign --verify` passes on disk
// even while the kernel rejects the signature at exec, so there is nothing cheaper to
// test — the only reliable repair is to re-sign. It runs once per daemon lifetime
// (both the chat and embedder sidecars resolve the SAME bin dir via
// llm.SidecarBinaryPath) and never blocks the spawn: a sign failure is a warning, not
// a fatal, because the binary may already be validly signed and the sidecar
// supervisor's OnStartError still catches a genuine codesign kill. No-op off darwin
// (llm.EnsureRuntimeBinariesSigned). This complements the install-time signing in
// cmd/updatecmd: install-time makes a fresh runtime runnable; this heals a runtime
// that is already on disk in the invalid state (e.g. installed by an older build).
func (d *Daemon) ensureBundledRuntimeSigned(binPath string) {
	d.runtimeSignOnce.Do(func() {
		binDir := filepath.Dir(binPath)
		if err := llm.EnsureRuntimeBinariesSigned(binDir); err != nil {
			log.Warn().Str("dir", binDir).Err(err).
				Msg("could not ad-hoc re-sign bundled runtime binaries; a macOS-invalid signature may SIGKILL the sidecar at spawn")
		}
	})
}
