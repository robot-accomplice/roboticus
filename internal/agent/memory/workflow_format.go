// Code organization: part of package memory, split from workflow.go (~500-line cap).
package memory

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

func scanWorkflowRow(rows *sql.Rows) (Workflow, error) {
	var (
		w                Workflow
		stepsRaw         sql.NullString
		preconditionsRaw sql.NullString
		errorModesRaw    sql.NullString
		contextTagsRaw   sql.NullString
		memoryState      sql.NullString
		lastUsedAt       sql.NullString
		createdAt        string
		updatedAt        sql.NullString
		successEvidence  sql.NullString
		failureEvidence  sql.NullString
	)
	if err := rows.Scan(
		&w.ID, &w.Name, &stepsRaw,
		&preconditionsRaw, &errorModesRaw, &contextTagsRaw,
		&w.Category, &w.Version, &w.Confidence, &memoryState,
		&w.SuccessCount, &w.FailureCount, &w.AvgDurationMs,
		&lastUsedAt, &createdAt, &updatedAt,
		&successEvidence, &failureEvidence,
	); err != nil {
		return w, err
	}
	w.Steps = decodeEvidenceList(stepsRaw.String)
	w.Preconditions = decodeEvidenceList(preconditionsRaw.String)
	w.ErrorModes = decodeEvidenceList(errorModesRaw.String)
	w.ContextTags = decodeEvidenceList(contextTagsRaw.String)
	if memoryState.Valid {
		w.MemoryState = memoryState.String
	} else {
		w.MemoryState = "active"
	}
	w.CreatedAt = parseProceduralTime(createdAt)
	if updatedAt.Valid {
		w.UpdatedAt = parseProceduralTime(updatedAt.String)
	}
	if lastUsedAt.Valid {
		w.LastUsedAt = parseProceduralTime(lastUsedAt.String)
	}
	w.SuccessEvidence = decodeEvidenceList(successEvidence.String)
	w.FailureEvidence = decodeEvidenceList(failureEvidence.String)
	return w, nil
}

func parseProceduralTime(s string) time.Time {
	for _, layout := range []string{"2006-01-02 15:04:05", time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// decodeEvidenceList safely parses a JSON array string into a slice of
// strings. Non-JSON or empty values decode to nil.
func decodeEvidenceList(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		// Tolerate raw free-text (older rows) by wrapping it as a single
		// entry rather than dropping the column on the floor.
		return []string{trimmed}
	}
	return out
}

// appendUniqueEvidence appends entry to list if it is not already present,
// trimming the list to the most recent maxEntries.
func appendUniqueEvidence(list []string, entry string, maxEntries int) []string {
	if entry == "" {
		return list
	}
	for _, item := range list {
		if item == entry {
			return list
		}
	}
	list = append(list, entry)
	if maxEntries > 0 && len(list) > maxEntries {
		list = list[len(list)-maxEntries:]
	}
	return list
}

func marshalStringSliceForStorage(items []string) (string, error) {
	if len(items) == 0 {
		return "[]", nil
	}
	buf, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	return string(buf), nil
}

// workflowQueryHint picks a concise keyword for the workflow query. Retrieval
// filters are wildcard-based, and a very long query string rarely matches
// anything useful; taking the last two meaningful tokens mirrors how
// retrievalKeywords.go extracts keywords elsewhere.
func workflowQueryHint(query string, filtered bool) string {
	if !filtered {
		return ""
	}
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) > 64 {
		trimmed = trimmed[:64]
	}
	return trimmed
}

// writeWorkflowSummary formats a workflow for inclusion in the procedural
// retrieval block. Output is concise (one heading line + one detail line) so
// multiple workflows fit within the retrieval token budget.
func writeWorkflowSummary(b *strings.Builder, wf Workflow) {
	success := wf.SuccessCount
	failure := wf.FailureCount
	total := success + failure
	pct := 0
	if total > 0 {
		pct = int((float64(success) / float64(total)) * 100)
	}
	fmt.Fprintf(b, "• workflow %q (v%d, %d/%d run(s), %d%% success, confidence=%.2f)\n",
		wf.Name, wf.Version, success, total, pct, wf.Confidence)
	if len(wf.Steps) > 0 {
		stepPreview := wf.Steps
		if len(stepPreview) > 4 {
			stepPreview = append([]string(nil), stepPreview[:4]...)
			stepPreview = append(stepPreview, "…")
		}
		fmt.Fprintf(b, "   steps: %s\n", strings.Join(stepPreview, " → "))
	}
	if len(wf.Preconditions) > 0 {
		fmt.Fprintf(b, "   preconditions: %s\n", strings.Join(wf.Preconditions, "; "))
	}
	if len(wf.ContextTags) > 0 {
		fmt.Fprintf(b, "   tags: %s\n", strings.Join(wf.ContextTags, ", "))
	}
}
