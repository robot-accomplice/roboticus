package db

import "time"

// EpochMs is the one way to turn a time into a stored timestamp: INTEGER
// milliseconds since the Unix epoch, UTC. Integers order correctly; text
// timestamps in two formats do not (KOP-434).
func EpochMs(t time.Time) int64 {
	return t.UnixMilli()
}
