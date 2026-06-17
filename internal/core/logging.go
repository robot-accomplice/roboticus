package core

import (
	"context"
	"io"
	"os"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// logging.go centralizes logger construction, level management, and contextual
// correlation so logging configuration is homogenous: every surface shares ONE
// logger format, ONE seam for changing the level, and ONE way to stamp
// per-request/turn/session correlation IDs onto log lines.

// Log output formats. Console is human-readable (interactive/dev); JSON is
// structured for a service-installed daemon whose logs are scraped by jq or a
// log aggregator.
const (
	LogFormatConsole = "console"
	LogFormatJSON    = "json"
)

// Correlation field keys. Centralized so the LogCtx seam and any reader
// (grep request_id=…) agree on one spelling instead of scattered literals.
const (
	LogFieldRequestID = "request_id"
	LogFieldSessionID = "session_id"
	LogFieldTurnID    = "turn_id"
)

// ConfigureLogger installs the canonical roboticus logger as the global logger.
// This is the only place the logger is constructed. Pass nil for the default
// destination (os.Stderr). format selects the encoding: LogFormatJSON emits
// structured JSON; anything else (the default) emits the human-readable console
// format with timestamps and caller info.
func ConfigureLogger(out io.Writer, format string) {
	if out == nil {
		out = os.Stderr
	}
	logger := zerolog.New(out).With().Timestamp().Caller().Logger()
	if !strings.EqualFold(strings.TrimSpace(format), LogFormatJSON) {
		logger = logger.Output(zerolog.ConsoleWriter{Out: out, TimeFormat: time.RFC3339})
	}
	log.Logger = logger
}

// SetLogLevel parses a level name (see ParseLogLevel) and applies it globally.
// It is the single seam for the log level, so initial setup and live config
// reload stay consistent.
func SetLogLevel(level string) {
	zerolog.SetGlobalLevel(ParseLogLevel(level))
}

// LogCtx returns a logger bound to whatever correlation IDs the context carries
// (request_id, session_id, turn_id). It is the context-propagation seam adapted
// from the go-facade-template WithContext pattern, done the zerolog-native way:
// callers on a request/turn path use core.LogCtx(ctx).Info()... and the
// correlation fields are stamped automatically, so a failure can be traced
// end-to-end with `grep turn_id=…` without threading IDs through every call.
func LogCtx(ctx context.Context) *zerolog.Logger {
	binder := log.Logger.With()
	if v := RequestIDFromCtx(ctx); v != "" {
		binder = binder.Str(LogFieldRequestID, v)
	}
	if v := SessionIDFromCtx(ctx); v != "" {
		binder = binder.Str(LogFieldSessionID, v)
	}
	if v := TurnIDFromCtx(ctx); v != "" {
		binder = binder.Str(LogFieldTurnID, v)
	}
	logger := binder.Logger()
	return &logger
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
