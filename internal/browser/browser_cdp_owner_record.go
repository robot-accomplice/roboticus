// browser_cdp_owner_record.go — what the framework records about the Chrome it launched.
//
// The marker began as a bare port number: enough to answer "is this serving endpoint mine to
// adopt?" and nothing else. It could not answer the question that matters after a crash — WHICH
// process is the leftover — so a Chrome outliving its daemon was findable only by probing the CDP
// port and inferring, and cleanup meant killing whatever held a port. That is the blind-port-kill
// shape this codebase refuses.
//
// Recording the PID at the moment of spawn makes the leftover a RECORDED FACT rather than an
// inference. It also keeps the cleanup honest: an exact PID, corroborated, one process at a time.

package browser

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// OwnerRecord is what a launch writes into the profile directory.
//
// ProfileDir is recorded even though the file LIVES in the profile directory, and that redundancy
// is the point: it is the corroborating fact that makes a PID safe to act on. PIDs are reused, so
// a live process bearing the recorded PID is not necessarily ours — but a live process whose
// command line names THIS profile directory is.
type OwnerRecord struct {
	Port int `json:"port"`
	// PID is 0 for a marker written before this record existed, or when the launch could not
	// observe its own child. Zero means "unknown", never "no process".
	PID        int    `json:"pid,omitempty"`
	ExecPath   string `json:"exec_path,omitempty"`
	ProfileDir string `json:"profile_dir,omitempty"`
	// LaunchedAt is RFC3339, for the operator reading a stale marker. Nothing branches on it: a
	// timestamp is not evidence of liveness.
	LaunchedAt string `json:"launched_at,omitempty"`
}

// parseOwnerRecord reads a marker in either format.
//
// The bare-port form is what every already-installed instance has on disk RIGHT NOW. Failing to
// parse it would silently disable adoption on upgrade — the browser would refuse its own running
// Chrome and the operator would lose their logged-in session — so the legacy form is not a
// deprecated path, it is a supported one.
func parseOwnerRecord(data []byte) (OwnerRecord, bool) {
	text := strings.TrimSpace(string(data))
	if text == "" {
		return OwnerRecord{}, false
	}
	if port, err := strconv.Atoi(text); err == nil {
		return OwnerRecord{Port: port}, true
	}
	var rec OwnerRecord
	if err := json.Unmarshal([]byte(text), &rec); err != nil || rec.Port == 0 {
		return OwnerRecord{}, false
	}
	return rec, true
}

func (r OwnerRecord) encode() ([]byte, error) { return json.Marshal(r) }

// ReadOwnerRecord returns what the last launch recorded about the Chrome it started for this
// profile directory, in either marker format. ok=false means there is nothing readable to act on.
//
// Exported because the mechanic must answer "is that process still running?" from the SAME record
// the launch wrote. A second reader that re-derived the marker path or re-parsed the format would
// be free to disagree with the launcher, and the action on the other end of that disagreement is
// terminating a process or deleting a profile.
func ReadOwnerRecord(profileDir string) (OwnerRecord, bool) {
	if strings.TrimSpace(profileDir) == "" {
		return OwnerRecord{}, false
	}
	data, err := os.ReadFile(filepath.Join(profileDir, cdpOwnerMarkerName))
	if err != nil {
		return OwnerRecord{}, false
	}
	return parseOwnerRecord(data)
}
