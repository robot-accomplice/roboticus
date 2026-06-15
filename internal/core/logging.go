package core

import (
	"io"
	"os"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// logging.go centralizes logger construction and level management so logging
// configuration is homogenous: every surface shares ONE logger format and ONE
// seam for changing the level, instead of each command/package constructing or
// re-leveling the logger on its own.

// ConfigureLogger installs the canonical roboticus logger — a human-readable
// console writer with timestamps and caller info — as the global logger. This is
// the only place the logger is constructed. Pass nil for the default
// destination (os.Stderr).
func ConfigureLogger(out io.Writer) {
	if out == nil {
		out = os.Stderr
	}
	log.Logger = zerolog.New(
		zerolog.ConsoleWriter{Out: out, TimeFormat: time.RFC3339},
	).With().Timestamp().Caller().Logger()
}

// SetLogLevel parses a level name (see ParseLogLevel) and applies it globally.
// It is the single seam for the log level, so initial setup and live config
// reload stay consistent.
func SetLogLevel(level string) {
	zerolog.SetGlobalLevel(ParseLogLevel(level))
}

// SuppressLogging silences logging until the returned restore func is called.
// It exists for controlled-output phases — e.g. the daemon's styled boot
// sequence — that must not be interleaved with structured log lines; the level
// is restored afterward. Use it instead of poking zerolog directly so all log
// level manipulation stays in one place.
func SuppressLogging() (restore func()) {
	prev := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.Disabled)
	return func() { zerolog.SetGlobalLevel(prev) }
}
