package daemon

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/rs/zerolog/log"
)

// EnvSidecarLogDir names a directory that receives one log file per bundled
// sidecar (chat, embedder, whisper). Unset means no file is written and the
// sidecar's stderr is kept only in the supervisor's bounded ring.
//
// WHY an env var and not a config key: this is an operator diagnostic lever on a
// single host, not a product setting, and it follows the same shape as the other
// sidecar overrides (llm.EnvChatSidecarPort and friends).
//
// WHY it exists at all: proc.Options keeps the last 8 KiB of a child's stderr and
// surfaces it only through Diagnostic(), which the supervisor reads when the child
// FAILS. A healthy llama-server therefore had its entire log stream discarded,
// including the one line per request that names how much of the prompt prefix it
// reused. A latency investigation into a cold prefill could not read that line.
const EnvSidecarLogDir = "ROBOTICUS_SIDECAR_LOG_DIR"

// sidecarStderrTee opens the log file for the named sidecar and returns a writer
// for proc.Options.StderrTee, or nil when EnvSidecarLogDir is unset or the file
// cannot be opened. It returns nil rather than an error on purpose: losing the
// diagnostic log must never stop the sidecar from serving.
//
// The file is opened in append mode and is never closed. It lives as long as the
// supervisor, which restarts the child into the same writer, so the log spans
// restarts instead of being truncated by each one.
func sidecarStderrTee(name string) io.Writer {
	dir := strings.TrimSpace(os.Getenv(EnvSidecarLogDir))
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Warn().Err(err).Str("dir", dir).Str("sidecar", name).
			Msg("sidecar log directory could not be created; keeping stderr in the bounded ring only")
		return nil
	}
	path := filepath.Join(dir, fmt.Sprintf("%s-sidecar.log", name))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		log.Warn().Err(err).Str("path", path).Str("sidecar", name).
			Msg("sidecar log file could not be opened; keeping stderr in the bounded ring only")
		return nil
	}
	log.Info().Str("path", path).Str("sidecar", name).Msg("sidecar stderr is being written to a log file")
	return f
}
