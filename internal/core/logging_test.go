package core

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

// TestLogCtxStampsCorrelationIDs verifies the forensics contract (Rule 14): a
// log emitted via LogCtx carries whatever correlation IDs the context holds, so
// a request/turn can be traced end-to-end by grepping a single ID. A logger
// that dropped these fields would silently break that trace — which is the WHY
// this test guards, not merely that JSON contains a string.
func TestLogCtxStampsCorrelationIDs(t *testing.T) {
	var buf bytes.Buffer
	ConfigureLogger(&buf, LogFormatJSON) // JSON so we can assert exact fields
	zerolog.SetGlobalLevel(zerolog.InfoLevel)

	ctx := WithRequestID(context.Background(), "req-1")
	ctx = WithSessionID(ctx, "sess-2")
	ctx = WithTurnID(ctx, "turn-3")

	LogCtx(ctx).Info().Msg("traced")

	var entry map[string]any
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		t.Fatalf("log line is not valid JSON: %v\nline: %s", err, buf.String())
	}
	for field, want := range map[string]string{
		LogFieldRequestID: "req-1",
		LogFieldSessionID: "sess-2",
		LogFieldTurnID:    "turn-3",
	} {
		if got, _ := entry[field].(string); got != want {
			t.Errorf("field %q = %q, want %q (correlation ID dropped — request tracing broken)", field, got, want)
		}
	}
}

// TestLogCtxOmitsAbsentIDs verifies LogCtx does not emit empty correlation
// fields when the context carries none — absent IDs must be absent, not "".
func TestLogCtxOmitsAbsentIDs(t *testing.T) {
	var buf bytes.Buffer
	ConfigureLogger(&buf, LogFormatJSON)
	zerolog.SetGlobalLevel(zerolog.InfoLevel)

	LogCtx(context.Background()).Info().Msg("bare")

	var entry map[string]any
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		t.Fatalf("log line is not valid JSON: %v", err)
	}
	for _, field := range []string{LogFieldRequestID, LogFieldSessionID, LogFieldTurnID} {
		if _, present := entry[field]; present {
			t.Errorf("field %q present on a context with no correlation IDs", field)
		}
	}
}

// TestConfigureLoggerJSONFormat verifies the json format selection emits
// machine-parseable output (the whole point of the option: a service-installed
// daemon's logs must be jq/aggregator-friendly).
func TestConfigureLoggerJSONFormat(t *testing.T) {
	var buf bytes.Buffer
	ConfigureLogger(&buf, LogFormatJSON)
	zerolog.SetGlobalLevel(zerolog.InfoLevel)

	LogCtx(context.Background()).Info().Str("k", "v").Msg("hello")

	if err := json.Unmarshal(buf.Bytes(), new(map[string]any)); err != nil {
		t.Fatalf("json format did not produce parseable JSON: %v\nline: %s", err, buf.String())
	}
}

// TestConfigureFileLoggerWritesToFile verifies the daemon file sink: operational
// logs land in the file (off the terminal), the directory is created, and the
// format selection is honored for the file. The WHY this guards: the operator
// bug was operational ERR rows polluting the terminal/progress UIs; if the
// logger silently kept writing to stderr this test must fail.
func TestConfigureFileLoggerWritesToFile(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "sub", DaemonLogFileName) // sub/ must be created

	if err := ConfigureFileLogger(logFile, LogFormatJSON, 7); err != nil {
		t.Fatalf("ConfigureFileLogger returned error: %v", err)
	}
	t.Cleanup(func() { ConfigureLogger(nil, LogFormatJSON) }) // close the file so Windows TempDir cleanup can delete it
	zerolog.SetGlobalLevel(zerolog.InfoLevel)

	LogCtx(context.Background()).Error().Str("k", "v").Msg("measured LLM provider failed")

	// One file per day: the caller supplies the path whose DIRECTORY is used, and
	// the sink writes today's dated file inside it.
	dated := filepath.Join(filepath.Dir(logFile), DaemonLogFileNameFor(time.Now()))
	data, err := os.ReadFile(dated)
	if err != nil {
		t.Fatalf("log file was not written: %v", err)
	}
	if !strings.Contains(string(data), "measured LLM provider failed") {
		t.Fatalf("operational log did not reach the file sink: %q", string(data))
	}
	// JSON format must be honored for the file (aggregator/jq + `roboticus logs`).
	if err := json.Unmarshal(bytes.TrimSpace(data), new(map[string]any)); err != nil {
		t.Fatalf("file sink did not honor json format: %v\nline: %s", err, string(data))
	}
}

// TestConfigureFileLoggerFallsBackOnOpenError verifies fail-loud behavior: when
// the log file cannot be opened, the function returns an error (so the caller
// can warn) AND leaves a working stderr logger rather than silently losing logs.
func TestConfigureFileLoggerFallsBackOnOpenError(t *testing.T) {
	dir := t.TempDir()
	// A path whose parent is a regular file cannot be created as a directory,
	// forcing MkdirAll to fail deterministically.
	notADir := filepath.Join(dir, "blocker")
	if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatalf("setup: %v", err)
	}
	logFile := filepath.Join(notADir, "logs", DaemonLogFileName)

	err := ConfigureFileLogger(logFile, LogFormatJSON, 7)
	if err == nil {
		t.Fatal("expected an error when the log file cannot be opened, got nil (silent log loss)")
	}
	// Logger must still be usable (pointed at stderr by the fallback). We can't
	// easily capture stderr here, but emitting must not panic and the global
	// logger must be set — exercise it to confirm it's wired.
	zerolog.SetGlobalLevel(zerolog.InfoLevel)
	LogCtx(context.Background()).Info().Msg("post-fallback")
}

// TestResolveDaemonLogFilePath verifies the daemon log path resolution: empty
// falls back to the default logs dir, an explicit dir is honored, and the file
// name matches what the `roboticus logs` consumer reads.
func TestResolveDaemonLogFilePath(t *testing.T) {
	got := ResolveDaemonLogFilePath("/var/roboticus/logs")
	want := filepath.Join("/var/roboticus/logs", DaemonLogFileName)
	if got != want {
		t.Errorf("explicit dir: got %q, want %q", got, want)
	}

	def := ResolveDaemonLogFilePath("")
	if filepath.Base(def) != DaemonLogFileName {
		t.Errorf("empty dir: file name = %q, want %q", filepath.Base(def), DaemonLogFileName)
	}
	if !strings.HasSuffix(filepath.Dir(def), filepath.Join(".roboticus", "logs")) {
		t.Errorf("empty dir did not resolve to default logs dir: %q", def)
	}
}

// TestConfigureLoggerConsoleFormat verifies the default/console format is the
// human-readable encoding (not JSON) — the interactive default.
func TestConfigureLoggerConsoleFormat(t *testing.T) {
	var buf bytes.Buffer
	ConfigureLogger(&buf, LogFormatConsole)
	zerolog.SetGlobalLevel(zerolog.InfoLevel)

	LogCtx(context.Background()).Info().Msg("hello")

	out := buf.String()
	if strings.HasPrefix(strings.TrimSpace(out), "{") {
		t.Errorf("console format produced JSON-looking output: %s", out)
	}
	if !strings.Contains(out, "hello") {
		t.Errorf("console output missing message: %s", out)
	}
}
