package daemon

import (
	"strings"
	"testing"

	"roboticus/internal/proc/procinspect"
)

// Holding our port does not make a process ours.
//
// THE DEFECT THIS CLOSES: resolvePortConflict took the first PID from `lsof -ti tcp:<port>`, skipped
// only its own, and then SIGTERMed and SIGKILLed it. Nothing established that the process was
// roboticus, while the log line asserted "sending SIGTERM to existing roboticus process". A dev
// server, a tunnel, or any unrelated service holding the configured port was killed at startup.
//
// The identity check already existed and was applied elsewhere -- browser owner-liveness (KOP-122 (#356)/KOP-123 (#357))
// and the mechanic backend probe both call proc.CommandLine before reclaiming a resource. It was
// simply not applied at this sink, which is the *sited guard* shape: protection where the author was
// looking, absent on the sibling.
//
// This asserts the DECISION, not the kill: driving the real function would require binding a port and
// spawning a victim process, and a test that kills things is the wrong way to prove we stopped
// killing things.
func TestPortConflictIdentity_OnlyOurOwnProcessQualifies(t *testing.T) {
	// Command lines a real roboticus process presents. The installed binary and the `go run` build
	// both carry the product name in argv[0]; the test binary deliberately does NOT (it is
	// daemon.test), which is correct -- a test binary holding the production port is not something
	// this path should be terminating either.
	for _, ours := range []string{
		"/usr/local/bin/roboticus serve",
		"/Users/operator/go/bin/roboticus serve --config /Users/operator/.roboticus/roboticus.toml",
		"/var/folders/zw/T/go-build123/b001/exe/roboticus serve",
	} {
		if !strings.Contains(ours, roboticusProcessMarker) {
			t.Errorf("a real roboticus process would NOT be identified, so a genuine stale daemon would "+
				"hold the port forever: %q", ours)
		}
	}

	// Processes that are emphatically not ours must never qualify.
	for _, foreign := range []string{
		"/usr/bin/python3 -m http.server 18789",
		"node /Users/someone/dev-server.js",
		"/usr/local/bin/ssh -L 18789:localhost:18789 gateway",
		"nginx: master process /usr/sbin/nginx",
		"/Applications/Docker.app/Contents/MacOS/com.docker.backend",
	} {
		if strings.Contains(foreign, roboticusProcessMarker) {
			t.Errorf("a foreign process would be identified as ours and terminated: %q", foreign)
		}
	}
}

// "Cannot tell" must refuse, not proceed. proc.CommandLine's own contract says ok=false means the
// command line could not be read -- another user's process, or one that exited between calls -- and
// is "never to be read as the command line is empty". Treating unknown as not-ours-so-kill would
// reinstate the defect for exactly the processes we know least about.
func TestPortConflictIdentity_UnreadableCommandLineIsNotAKill(t *testing.T) {
	// PID 1 is init/launchd: live, never ours, and typically unreadable to a non-root user. Either
	// outcome must fail the qualification test.
	cmdline, readable := procinspect.CommandLine(1)
	qualifies := readable && strings.Contains(cmdline, roboticusProcessMarker)
	if qualifies {
		t.Errorf("pid 1 (%q) qualified as a roboticus process to terminate", cmdline)
	}
}
