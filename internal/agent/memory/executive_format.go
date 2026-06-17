// Code organization: part of package memory, split from executive.go (~500-line cap).
package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"roboticus/internal/db"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

func (mm *Manager) recordExecutiveEntry(
	ctx context.Context,
	sessionID, taskID, entryType, content string,
	importance int,
	payload any,
	uniquePerTask bool,
) error {
	if mm.store == nil {
		return nil
	}
	if sessionID == "" {
		return fmt.Errorf("record executive entry: session_id is required")
	}
	if taskID == "" {
		return fmt.Errorf("record executive entry: task_id is required")
	}
	if strings.TrimSpace(content) == "" {
		return fmt.Errorf("record executive entry: content is required")
	}

	var payloadJSON sql.NullString
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("record executive entry: marshal payload: %w", err)
		}
		// An empty JSON object payload is not useful; skip it.
		if string(data) != "null" && string(data) != "{}" {
			payloadJSON = sql.NullString{String: string(data), Valid: true}
		}
	}

	if uniquePerTask {
		if _, err := mm.store.ExecContext(ctx,
			`DELETE FROM working_memory
			  WHERE session_id = ? AND task_id = ? AND entry_type = ?`,
			sessionID, taskID, entryType,
		); err != nil {
			log.Warn().Err(err).Msg("executive: failed to delete prior entry")
		}
	}

	_, err := mm.store.ExecContext(ctx,
		`INSERT INTO working_memory (id, session_id, entry_type, content, importance, task_id, payload)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		db.NewID(), sessionID, entryType, content, importance, taskID, payloadJSON,
	)
	if err != nil {
		return fmt.Errorf("record executive entry: insert: %w", err)
	}
	return nil
}

func scanExecutiveEntry(rows *sql.Rows) (ExecutiveEntry, error) {
	var (
		entry     ExecutiveEntry
		taskID    sql.NullString
		payload   sql.NullString
		createdAt string
	)
	if err := rows.Scan(
		&entry.ID, &entry.SessionID, &taskID, &entry.EntryType,
		&entry.Content, &entry.Importance, &payload, &createdAt,
	); err != nil {
		return entry, err
	}
	if taskID.Valid {
		entry.TaskID = taskID.String
	}
	if payload.Valid && payload.String != "" {
		var generic map[string]any
		if err := json.Unmarshal([]byte(payload.String), &generic); err == nil {
			entry.Payload = generic
		}
	}
	if t, err := time.Parse("2006-01-02 15:04:05", createdAt); err == nil {
		entry.CreatedAt = t
	} else if t, err := time.Parse(time.RFC3339, createdAt); err == nil {
		entry.CreatedAt = t
	}
	return entry, nil
}

func appendExecutiveEntry(state *ExecutiveState, entry ExecutiveEntry) {
	switch entry.EntryType {
	case EntryPlan:
		state.Plans = append(state.Plans, entry)
	case EntryAssumption:
		state.Assumptions = append(state.Assumptions, entry)
	case EntryUnresolvedQuestion:
		state.UnresolvedQuestions = append(state.UnresolvedQuestions, entry)
	case EntryVerifiedConclusion:
		state.VerifiedConclusions = append(state.VerifiedConclusions, entry)
	case EntryDecisionCheckpoint:
		state.DecisionCheckpoints = append(state.DecisionCheckpoints, entry)
	case EntryStoppingCriteria:
		state.StoppingCriteria = append(state.StoppingCriteria, entry)
	}
}

// FormatForContext renders the executive state as a compact text block that
// can be injected into the [Working State] section of the assembled context.
// The renderer is deliberately short so it does not starve evidence/gaps
// sections of the working-memory token budget.
func (s *ExecutiveState) FormatForContext() string {
	if s == nil || s.IsEmpty() {
		return ""
	}
	var b strings.Builder
	if s.TaskID != "" {
		b.WriteString("Task: " + s.TaskID + "\n")
	}
	writeSection(&b, "Plan", s.Plans)
	writeSection(&b, "Assumptions", s.Assumptions)
	writeSection(&b, "Unresolved questions", s.UnresolvedQuestions)
	writeSection(&b, "Verified conclusions", s.VerifiedConclusions)
	writeSection(&b, "Decision checkpoints", s.DecisionCheckpoints)
	writeSection(&b, "Stopping criteria", s.StoppingCriteria)
	return strings.TrimRight(b.String(), "\n")
}

func writeSection(b *strings.Builder, label string, entries []ExecutiveEntry) {
	if len(entries) == 0 {
		return
	}
	b.WriteString(label + ":\n")
	for _, entry := range entries {
		b.WriteString("- " + entry.Content)
		if detail := formatPayloadShort(entry); detail != "" {
			b.WriteString(" (" + detail + ")")
		}
		b.WriteString("\n")
	}
}

func formatPayloadShort(entry ExecutiveEntry) string {
	if entry.Payload == nil {
		return ""
	}
	switch entry.EntryType {
	case EntryPlan:
		if steps, ok := entry.Payload["steps"].([]any); ok && len(steps) > 0 {
			var labels []string
			for _, step := range steps {
				if s, ok := step.(string); ok && s != "" {
					labels = append(labels, s)
				}
			}
			if len(labels) > 0 {
				return "steps=" + strings.Join(labels, " → ")
			}
		}
	case EntryDecisionCheckpoint:
		chosen, _ := entry.Payload["chosen"].(string)
		if chosen != "" {
			return "chose " + chosen
		}
	case EntryStoppingCriteria:
		if cond, ok := entry.Payload["condition"].(string); ok && cond != "" {
			return cond
		}
	case EntryAssumption:
		if conf, ok := entry.Payload["confidence"].(float64); ok && conf > 0 {
			return fmt.Sprintf("confidence=%.2f", conf)
		}
	}
	return ""
}
