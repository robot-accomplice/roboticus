// Code organization: the outbound write queue's operator routes. They live apart from admin.go
// because the queue is a surface of its own, and admin.go is already near the file size limit.
package routes

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/db"
	"roboticus/internal/outboundstate"
)

// TopicOutbound is the WebSocket topic the queue pushes on. It is declared here, beside the routes
// that raise it, and the api package aliases it, so the topic name has one definition.
const TopicOutbound = "outbound"

// outboundLimit reads the list limit from the query, falling back to the repository default. A
// value that does not parse is treated as absent rather than refused: a bad limit must not hide the
// queue from an operator.
func outboundLimit(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n <= 0 {
		return db.DefaultOutboundListLimit
	}
	return n
}

func writeOutboundQueue(w http.ResponseWriter, r *http.Request, store *db.Store, status string) {
	view, err := outboundstate.ReadQueue(r.Context(), store, status, outboundLimit(r))
	if err != nil {
		if errors.Is(err, outboundstate.ErrUnknownStatus) {
			writeError(w, http.StatusBadRequest, "unknown outbound write status")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// GetOutboundWrites lists one status of the queue. The status defaults to pending, which is the
// work the queue still owes its targets.
func GetOutboundWrites(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		status := r.URL.Query().Get("status")
		if status == "" {
			status = db.OutboundPending
		}
		writeOutboundQueue(w, r, store, status)
	}
}

// GetOutboundDeadLetters lists the writes that exhausted their attempts.
func GetOutboundDeadLetters(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeOutboundQueue(w, r, store, db.OutboundDeadLetter)
	}
}

// GetOutboundAttempts returns the attempt trail of one write.
func GetOutboundAttempts(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		attempts, err := outboundstate.ReadAttempts(r.Context(), store, chi.URLParam(r, "id"))
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"attempts": attempts})
	}
}

// ReplayOutboundDeadLetter returns one dead-lettered write to pending.
func ReplayOutboundDeadLetter(store *db.Store, notifiers ...topicNotifier) http.HandlerFunc {
	notifier := firstTopicNotifier(notifiers)
	return func(w http.ResponseWriter, r *http.Request) {
		result, err := outboundstate.Replay(r.Context(), store, chi.URLParam(r, "id"), time.Now().UTC())
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeError(w, http.StatusNotFound, "outbound write not found or not dead-lettered")
				return
			}
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if notifier != nil {
			notifier.NotifyTopicChanged(TopicOutbound)
		}
		writeJSON(w, http.StatusOK, result)
	}
}

// PruneOutboundSucceeded removes succeeded writes older than the requested age. Only succeeded
// writes go: a dead letter is the audit trail of a write that never landed.
func PruneOutboundSucceeded(store *db.Store, notifiers ...topicNotifier) http.HandlerFunc {
	notifier := firstTopicNotifier(notifiers)
	return func(w http.ResponseWriter, r *http.Request) {
		var age time.Duration
		if hours, err := strconv.Atoi(r.URL.Query().Get("older_than_hours")); err == nil && hours > 0 {
			age = time.Duration(hours) * time.Hour
		}
		result, err := outboundstate.PruneSucceeded(r.Context(), store, age, time.Now().UTC())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if notifier != nil {
			notifier.NotifyTopicChanged(TopicOutbound)
		}
		writeJSON(w, http.StatusOK, result)
	}
}
