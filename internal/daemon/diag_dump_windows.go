//go:build windows

package daemon

import "kopos/internal/core"

// installDiagDumpSignal is a no-op on Windows: there is no SIGUSR1. A goroutine dump
// there would use a different trigger (a debug build or a control endpoint); the
// crash-capture half of #6 for Windows is tracked separately.
func installDiagDumpSignal(*core.Config) {}
