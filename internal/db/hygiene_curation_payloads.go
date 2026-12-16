package db

import (
	"context"
	"strings"
	"time"
)

// The memory curation logs (migrations 205 to 212) record each model request of idle curation with
// its exact request and reply (Rule 13): one row per message, fact or tool-result chunk. A row is
// also the watermark that stops curation from sending the same unit again, so a row may not be
// deleted while its source exists. The session delete removes it with its source.
//
// The payload is not bounded that way. A long-lived session keeps its rows, and a source extraction
// request holds up to memory.source_extraction.chunk_runes of mail or web text. The payload answers
// RCA questions only, so it is cleared after the same window as other diagnostics, and the row
// keeps its key, status, attempts, chunk hash, counts and error. No code reads a payload back:
// a retry builds its request again from the source.

// curationPayloadLog names a curation log and the columns that hold a model request or reply.
type curationPayloadLog struct {
	table   string
	columns []string
}

var requestReply = []string{"request", "response"}

// curationPayloadLogs are the curation logs whose payloads clearAgedCurationPayloads clears. The
// retention registry classifies each of them; TestCurationPayloads_EveryCurationLogIsCleared
// fails when a log with a request column is missing here.
var curationPayloadLogs = []curationPayloadLog{
	{"fact_extraction_log", requestReply},
	{"image_description_log", requestReply},
	{"entity_typing_log", requestReply},
	{"episode_summary_log", requestReply},
	{"fact_durability_log", requestReply},
	{"correction_log", []string{"request", "response", "confirm_request", "confirm_response", "repeat_request", "repeat_response"}},
	{"source_extraction_log", requestReply},
	{"inspiration_log", requestReply},
}

// clearAgedCurationPayloads empties the payload columns of curation log rows older than the
// diagnostics window (the same window and floor as repairAgedTelemetry). It returns the rows changed.
func (s *Store) clearAgedCurationPayloads(ctx context.Context, retentionDays int, now time.Time) (int64, error) {
	var total int64
	for _, log := range curationPayloadLogs {
		set := make([]string, len(log.columns))
		held := make([]string, len(log.columns))
		for i, c := range log.columns {
			set[i] = c + " = ''"
			held[i] = "COALESCE(" + c + ", '') <> ''"
		}
		pred, args := agedRowPredicate(retentionRule{
			CutoffColumn:     cutoffColumnFor(log.table),
			ExtraWhere:       "(" + strings.Join(held, " OR ") + ")", // a cleared row is not written again
			MinRetentionDays: turnDiagnosticRetentionMinDays,
		}, retentionDays, now)
		res, err := s.ExecContext(ctx, "UPDATE "+log.table+" SET "+strings.Join(set, ", ")+" WHERE "+pred, args...)
		if err != nil {
			return total, err
		}
		if n, cErr := res.RowsAffected(); cErr == nil {
			total += n
		}
	}
	return total, nil
}
