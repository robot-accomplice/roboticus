package core

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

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
