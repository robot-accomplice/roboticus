package daemon

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/proc/procinspect"
)

// roboticusProcessMarker identifies one of our own processes in a command line, so the port-conflict
// path never terminates a process it has not identified. Matched as a substring because the binary is
// invoked under several shapes -- an installed `roboticus serve`, a `go run .` build in a temp
// directory, and a test binary -- all of which carry the product name in argv[0].
const roboticusProcessMarker = "roboticus"

// resolvePortConflict checks if the target port is already in use and attempts
// to resolve the conflict by signaling the existing process.
// Matches Rust's port conflict resolution: SIGTERM → wait 2s → SIGKILL → retry.
func resolvePortConflict(port int) {
	addr := fmt.Sprintf(":%d", port)
	ln, err := net.Listen("tcp", addr)
	if err == nil {
		// Port is free.
		_ = ln.Close()
		return
	}

	log.Warn().Int("port", port).Msg("port already in use, attempting to resolve conflict")

	// Find the PID holding the port via lsof (Unix) or netstat (cross-platform).
	// Best-effort: if we can't find it, log and let the API server handle the error.
	cmd := exec.Command("lsof", "-ti", fmt.Sprintf("tcp:%d", port))
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		log.Warn().Int("port", port).Msg("could not identify process on port, API server will report the error")
		return
	}

	pidStr := strings.TrimSpace(string(out))
	// lsof may return multiple PIDs (one per line); take the first.
	if idx := strings.Index(pidStr, "\n"); idx > 0 {
		pidStr = pidStr[:idx]
	}
	pid, err := strconv.Atoi(pidStr)
	if err != nil {
		log.Warn().Str("pid_raw", pidStr).Msg("could not parse PID from lsof output")
		return
	}

	// Skip if it's our own PID.
	if pid == os.Getpid() {
		return
	}

	// IDENTIFY BEFORE KILLING. Holding our configured port does not make a process ours: a dev
	// server, a tunnel, another app, or an unrelated service can hold it, and this path SIGTERMs and
	// then SIGKILLs whatever it finds. The log line below claimed it was "sending SIGTERM to existing
	// roboticus process" while nothing had established that.
	//
	// proc.CommandLine is the same check the browser owner-liveness path (KOP-122 (#356)/KOP-123 (#357)) and the mechanic
	// backend probe already use before reclaiming a resource; it was simply not applied at this sink.
	// ok=false means "cannot tell" -- the process belongs to another user, or exited between calls --
	// and per that helper's contract it is never to be read as "not ours". Both unknown and
	// not-ours REFUSE, because killing a process we cannot identify is worse than failing to bind:
	// the operator gets a clear message and their process keeps running.
	cmdline, readable := procinspect.CommandLine(pid)
	if !readable || !strings.Contains(cmdline, roboticusProcessMarker) {
		detail := "its command line could not be read"
		if readable {
			detail = "it is not a roboticus process"
		}
		log.Warn().Int("pid", pid).Int("port", port).Str("reason", detail).
			Msg("port is held by a process this daemon will not terminate; free the port or configure a different one")
		return
	}

	proc, err := os.FindProcess(pid)
	if err != nil {
		log.Warn().Int("pid", pid).Err(err).Msg("could not find process")
		return
	}

	// Send SIGTERM first (graceful shutdown).
	log.Info().Int("pid", pid).Int("port", port).Str("cmdline", cmdline).Msg("sending SIGTERM to the identified roboticus process holding the port")
	if err := proc.Signal(syscall.SIGTERM); err != nil {
		log.Warn().Err(err).Int("pid", pid).Msg("SIGTERM failed")
		return
	}

	// Wait up to 2 seconds for the process to exit.
	time.Sleep(2 * time.Second)

	// Check if port is now free.
	ln, err = net.Listen("tcp", addr)
	if err == nil {
		_ = ln.Close()
		log.Info().Int("port", port).Msg("port conflict resolved via SIGTERM")
		return
	}

	// Force kill if still holding.
	log.Warn().Int("pid", pid).Msg("SIGTERM did not free port, sending SIGKILL")
	_ = proc.Signal(syscall.SIGKILL)
	time.Sleep(500 * time.Millisecond)
}
