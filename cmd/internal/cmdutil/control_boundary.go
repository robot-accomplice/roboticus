package cmdutil

import "fmt"

// NonRESTControlUnavailable is the temporary CLI/TUI failure mode for commands
// whose only historical implementation was Roboticus API loopback. Do not
// replace this with API calls; implement a shared local or daemon-control seam.
func NonRESTControlUnavailable(surface string) error {
	return fmt.Errorf("%s is unavailable until a non-REST local/control seam is implemented; Roboticus-owned CLI/TUI/Web UI code must not call /api/** internally", surface)
}
