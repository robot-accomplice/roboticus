package db

import "time"

// EpochMs is the one way to turn a time into a stored timestamp: INTEGER
// milliseconds since the Unix epoch, UTC. Integers order correctly; text
// timestamps in two formats do not (KOP-434).
func EpochMs(t time.Time) int64 {
	return t.UnixMilli()
}

// TimeFromEpochMs reads a stored timestamp back. It is the inverse of EpochMs.
func TimeFromEpochMs(ms int64) time.Time {
	return time.UnixMilli(ms).UTC()
}

// EpochMsPtr is EpochMs for a nullable column: nil stays NULL.
func EpochMsPtr(t *time.Time) *int64 {
	if t == nil {
		return nil
	}
	ms := EpochMs(*t)
	return &ms
}

// TimePtrFromEpochMs reads a nullable stored timestamp back: NULL stays nil.
func TimePtrFromEpochMs(ms *int64) *time.Time {
	if ms == nil {
		return nil
	}
	t := TimeFromEpochMs(*ms)
	return &t
}

// EpochMsText formats a nullable stored timestamp as RFC3339 UTC for display and
// JSON. NULL becomes "".
func EpochMsText(ms *int64) string {
	if ms == nil {
		return ""
	}
	return TimeFromEpochMs(*ms).Format(time.RFC3339)
}
