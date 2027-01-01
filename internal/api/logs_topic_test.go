package api

import (
	"io"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// TestLogsTopic_PopulatesFromLogger proves the END-TO-END path the dashboard log
// tail reads: a log.Info() event flows through core.AttachLogSink -> LogRingBuffer
// -> buildLogsSnapshot entries. This is the path that was broken (buffer never
// written), producing the operator's "No log entries captured yet".
func TestLogsTopic_PopulatesFromLogger(t *testing.T) {
	buf := NewLogRingBuffer(100)
	core.ConfigureLogger(io.Discard, core.LogFormatJSON)
	core.AttachLogSink(buf)
	defer core.AttachLogSink(nil)
	zerolog.SetGlobalLevel(zerolog.InfoLevel)

	log.Info().Str("topic", "logs").Msg("integration-log-line")

	state := &AppState{LogBuf: buf}
	snap, _ := buildLogsSnapshot(state)().(map[string]any)
	entries, _ := snap["entries"].([]LogEntry)
	found := false
	for _, e := range entries {
		if strings.Contains(e.Message, "integration-log-line") {
			found = true
		}
	}
	if !found {
		t.Fatalf("log tail did not populate from the logger; entries=%+v", entries)
	}
}
