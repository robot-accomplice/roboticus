package routes

import (
	"net/http"
	"strconv"
	"time"
)

// parseIntParam extracts an integer query param with a fallback default.
func parseIntParam(r *http.Request, key string, fallback int) int {
	v := r.URL.Query().Get(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return fallback
	}
	return n
}

// processStartTime records when the process started, used for uptime reporting.
var processStartTime = time.Now()

// ProcessStartTime returns the shared API process start timestamp for status
// producers that need route-compatible uptime.
func ProcessStartTime() time.Time {
	return processStartTime
}
