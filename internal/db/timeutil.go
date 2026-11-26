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
