package core

import (
	"fmt"
	"os"
	"strings"
)

// CaptureTempPrefix names every scratch directory the media-capture subsystems
// create in the system temp area, and is the SINGLE SOURCE the mechanic's disk
// domain scans for.
//
// Each of camera, video and voice used to call os.MkdirTemp with its own
// hand-written prefix ("roboticus-imagesnap-", "roboticus-video-frames-",
// "roboticus-piper-", ...). Any sweep for them would have been a second
// hand-written list of the same names, drifting the first time a subsystem added
// a capture path -- and a stranded capture dir is invisible: it lives outside the
// instance tree, so nothing in the instance's own disk accounting ever sees it.
// Creation and reclamation now share one prefix by construction.
//
// These directories are transient by contract: the creator removes its own
// directory when the capture completes. One that survives is evidence its process
// died mid-capture, which is precisely what makes it reclaimable.
const CaptureTempPrefix = "roboticus-capture-"

// NewCaptureTempDir creates a scratch directory for one transient media capture.
// kind is a short subsystem label ("imagesnap", "voice-record") recorded in the
// directory name so a stranded directory says what produced it.
//
// Callers must still remove their own directory on the success path; this only
// guarantees that the one they leave behind on a crash is findable.
func NewCaptureTempDir(kind string) (string, error) {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return "", fmt.Errorf("%w: capture temp dir requires a kind label", ErrConfig)
	}
	return os.MkdirTemp("", CaptureTempPrefix+kind+"-*")
}
