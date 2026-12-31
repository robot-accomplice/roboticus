package daemon

import (
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	voicePresenceMaxAge      = 2 * time.Minute
	voiceAwakeIdleMaxSeconds = 300 // 5 minutes of keyboard/mouse/trackpad inactivity
	voiceRecentTurnWindow    = 10 * time.Minute
)

// knownUserNearbyAndAwake checks two independent physical/activity signals before
// allowing proactive spoken voice output:
//  1. A KNOWN enrolled person was recognized on camera within voicePresenceMaxAge.
//  2. The user is actively AWAKE — confirmed either by recent macOS HID input
//     (keyboard/mouse/trackpad idle <= 5m) or a recent interactive human turn
//     within 10m. Fails closed (awake=false) if neither confirms wakefulness.
func (d *Daemon) knownUserNearbyAndAwake(ctx context.Context) (person string, nearby bool, awake bool, idleSec int) {
	idleSec = -1
	if d == nil {
		return "", false, false, idleSec
	}
	person = d.CurrentRecognizedPerson(voicePresenceMaxAge)
	nearby = person != ""
	if !nearby {
		return "", false, false, idleSec
	}

	if secs, ok := hostHIDIdleSeconds(ctx); ok {
		idleSec = secs
		if secs >= 0 && secs <= voiceAwakeIdleMaxSeconds {
			return person, true, true, idleSec
		}
	}
	if d.hasRecentHumanTurn(ctx, voiceRecentTurnWindow) {
		return person, true, true, idleSec
	}
	return person, true, false, idleSec
}

// hostHIDIdleSeconds returns seconds since the last keyboard/mouse/trackpad
// event on macOS via ioreg. Returns (0, false) on unsupported platforms or error.
func hostHIDIdleSeconds(ctx context.Context) (int, bool) {
	if runtime.GOOS != "darwin" {
		return 0, false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(probeCtx, "ioreg", "-c", "IOHIDSystem").Output()
	if err != nil {
		return 0, false
	}
	return parseIOHIDIdleSeconds(string(out))
}

func parseIOHIDIdleSeconds(output string) (int, bool) {
	for _, line := range strings.Split(output, "\n") {
		if !strings.Contains(line, `"HIDIdleTime"`) {
			continue
		}
		idx := strings.LastIndex(line, "=")
		if idx < 0 {
			continue
		}
		raw := strings.TrimSpace(line[idx+1:])
		ns, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || ns < 0 {
			continue
		}
		return int(ns / 1_000_000_000), true
	}
	return 0, false
}

func (d *Daemon) hasRecentHumanTurn(ctx context.Context, window time.Duration) bool {
	if d == nil || d.store == nil {
		return false
	}
	cutoff := time.Now().UTC().Add(-window).Format("2006-01-02 15:04:05")
	var cnt int
	err := d.store.QueryRowContext(ctx, `
SELECT COUNT(*) FROM turns
WHERE channel NOT IN ('agency', 'cron', 'heartbeat', 'system')
  AND created_at >= ?`, cutoff).Scan(&cnt)
	return err == nil && cnt > 0
}
