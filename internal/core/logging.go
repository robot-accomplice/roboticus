package core

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// DaemonLogFileName is the operational log file the daemon writes inside
// Server.LogDir. The `roboticus logs` command reads *.log files from that same
// directory, so the producer (this sink) and the consumer (the logs command)
// agree on one location.
const DaemonLogFileName = "roboticus.log"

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

// logOut/logFormat/logSink remember the configured destination + format so an
// in-memory sink can be attached AFTER the logger is first configured (the
// dashboard LogRingBuffer is created later in boot) without losing the original
// file/console output.
var (
	logOut    io.Writer = os.Stderr
	logFormat string
	logSink   io.Writer
	// currentLogWriter is the rotating file sink, held so reconfiguring the logger
	// closes the file it owns instead of leaking the descriptor.
	currentLogWriter *dailyLogWriter
)

// ConfigureLogger installs the canonical roboticus logger as the global logger.
// This is the only place the logger is constructed. Pass nil for the default
// destination (os.Stderr). format selects the encoding: LogFormatJSON emits
// structured JSON; anything else (the default) emits the human-readable console
// format with timestamps and caller info. A sink attached via AttachLogSink is
// preserved across reconfiguration.
func ConfigureLogger(out io.Writer, format string) {
	if out == nil {
		out = os.Stderr
	}
	if currentLogWriter != nil && out != io.Writer(currentLogWriter) {
		_ = currentLogWriter.Close()
		currentLogWriter = nil
	}
	logOut = out
	logFormat = format
	rebuildLogger()
}

// AttachLogSink tees every log event (as JSON) to an additional writer on top of
// the configured file/console output. The dashboard's in-memory LogRingBuffer is
// attached here so the Observability "Errors & Logs" live tail actually receives
// logs; without this the buffer never fills (it implements io.Writer but nothing
// wrote to it). Pass nil to detach.
func AttachLogSink(sink io.Writer) {
	logSink = sink
	rebuildLogger()
}

// rebuildLogger reconstructs the global logger from the stored destination/format
// plus the optional in-memory sink. zerolog emits JSON to every writer in the
// MultiLevelWriter; the ConsoleWriter reformats it for the terminal/file while the
// sink (e.g. LogRingBuffer) receives the raw JSON it can parse.
func rebuildLogger() {
	primary := logOut
	if !strings.EqualFold(strings.TrimSpace(logFormat), LogFormatJSON) {
		primary = zerolog.ConsoleWriter{Out: logOut, TimeFormat: time.RFC3339}
	}
	w := primary
	if logSink != nil {
		w = zerolog.MultiLevelWriter(primary, logSink)
	}
	// Redaction sits BENEATH the logger and above every destination, so console, file and the
	// in-memory sink are covered by one pass. See logging_redact.go for why this is not done at the
	// call sites: a key travels in a URL inside a wrapped *url.Error, and is invisible from the
	// line that logs it.
	log.Logger = zerolog.New(newRedactingLogWriter(w)).With().Timestamp().Caller().Logger()
}

// ResolveDaemonLogFilePath returns the absolute path the daemon should write its
// operational log to. logDir is the raw Server.LogDir value (which may be empty,
// or tilde-prefixed). Empty falls back to the same default as DefaultConfig
// (<dataDir>/logs); a leading ~ is expanded. The file name is DaemonLogFileName,
// matching what the `roboticus logs` command reads back.
func ResolveDaemonLogFilePath(logDir string) string {
	dir := strings.TrimSpace(logDir)
	if dir == "" {
		dir = filepath.Join(homeDir(), ".roboticus", "logs")
	} else {
		dir = expandTilde(dir)
	}
	return filepath.Join(dir, DaemonLogFileName)
}

// ConfigureFileLogger routes operational logs to a file at logFilePath instead
// of the terminal. This is the daemon path: the long-running `serve` process
// must not barf its operational log lines (ERR/WARN/INFO) onto the operator's
// terminal where they corrupt progress spinners and interactive UIs. The same
// format selection as ConfigureLogger is honored for the file (LogFormatJSON
// emits structured JSON; anything else emits the console format).
//
// Output goes to ONE FILE PER DAY, and maxDays is both the retention window and
// the resulting file count. A single ever-growing file made a search return
// five-week-old lines with nothing marking them stale.
//
// Fail-loud: if the directory or file cannot be created/opened, the logger is
// left pointing at stderr (via ConfigureLogger) so logs are never silently
// lost, and the open error is returned for the caller to surface as a single
// clear warning.
func ConfigureFileLogger(logFilePath, format string, maxDays int) error {
	dir := filepath.Dir(logFilePath)
	w, err := newDailyLogWriter(dir, maxDays, time.Now())
	if err != nil {
		ConfigureLogger(nil, format)
		return err
	}
	ConfigureLogger(w, format)
	currentLogWriter = w
	return nil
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

// DivertLoggingToFile sends log output to path for the duration of a controlled-output phase,
// returning a restore func and a counter of ERROR-or-worse lines captured while diverted.
//
// THE DEFECT THIS CLOSES, repeatedly. A CLI command that renders a table writes to stdout while
// the global logger writes to stderr, and the two interleave: a benchmark run had an ERR line
// land inside its own results table, and before that a wall of red mid-table from a per-row
// diagnostic. The reader sees a structured report shot through with log lines, which does not read
// as "a warning occurred", it reads as the application failing.
//
// SuppressLogging is the wrong instrument for this. It sets the global level to Disabled, so a
// genuine error that happens during the phase is destroyed rather than relocated, and the operator
// is left with a clean table and no idea anything went wrong. Diverting keeps every line, in a file
// the operator can read, and the count lets the caller say "N errors were logged" once, in the
// structured output, instead of N times through the middle of it.
//
// Restore is safe to call once; the file is closed with it.
func DivertLoggingToFile(path string) (restore func(), errorCount func() int) {
	noop := func() {}
	zero := func() int { return 0 }
	if strings.TrimSpace(path) == "" {
		return noop, zero
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return noop, zero
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		// Diverting is an output-hygiene improvement, never a reason to fail the command that
		// asked for it. Unable to divert means logs keep going where they were going.
		return noop, zero
	}
	prevOut, prevFormat := logOut, logFormat
	counter := &errorLineCounter{}
	prevSink := logSink
	logSink = counter
	ConfigureLogger(f, prevFormat)
	return func() {
		logSink = prevSink
		ConfigureLogger(prevOut, prevFormat)
		_ = f.Close()
	}, counter.Count
}

// errorLineCounter counts log lines at ERROR level or worse. It reads the level out of the JSON
// the sink receives rather than being told by the caller, so it cannot drift from what was
// actually logged.
type errorLineCounter struct {
	mu sync.Mutex
	n  int
}

func (c *errorLineCounter) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(`"level":"error"`)) || bytes.Contains(p, []byte(`"level":"fatal"`)) {
		c.mu.Lock()
		c.n++
		c.mu.Unlock()
	}
	return len(p), nil
}

func (c *errorLineCounter) Count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}
