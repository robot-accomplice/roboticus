package core

import (
	"bytes"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// TestAttachLogSink_ReceivesLogs proves a sink attached after ConfigureLogger
// actually receives emitted log events (the bug: LogRingBuffer was never wired,
// so the Observability log tail was always empty).
func TestAttachLogSink_ReceivesLogs(t *testing.T) {
	zerolog.SetGlobalLevel(zerolog.InfoLevel)
	var primary, sink bytes.Buffer
	ConfigureLogger(&primary, LogFormatJSON)
	AttachLogSink(&sink)
	defer AttachLogSink(nil)

	log.Info().Str("k", "v").Msg("hello-sink")

	if !strings.Contains(sink.String(), "hello-sink") {
		t.Fatalf("sink did not receive the log event; got %q", sink.String())
	}
	if !strings.Contains(primary.String(), "hello-sink") {
		t.Fatalf("primary output should still receive the log event too")
	}
	// JSON to the sink (so a parser like LogRingBuffer can read it)
	if !strings.Contains(sink.String(), "\"k\":\"v\"") {
		t.Fatalf("sink should get JSON; got %q", sink.String())
	}
}
