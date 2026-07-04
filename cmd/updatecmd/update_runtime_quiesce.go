// Code organization: this file is part of package updatecmd, split from
// update_runtime.go by responsibility to honor the ~500-line file cap.

package updatecmd

import (
	"context"
	"runtime"
	"strings"
	"time"

	"roboticus/cmd/internal/cmdutil"
)

// embedderResumeTimeout bounds the resume control call. It uses a fresh context
// (not the upgrade's, which may be near-deadline after a slow extract) so resume
// always gets a chance to run.
const embedderResumeTimeout = 15 * time.Second

// extractEmbedderRuntime replaces the bundled embedder runtime in place, first
// asking a running daemon to release the files it maps. See
// extractEmbedderRuntimeQuiescing for the platform policy.
func extractEmbedderRuntime(ctx context.Context, archivePath, assetName, destRoot string) error {
	client, clientErr := cmdutil.DaemonControlClient()
	quiesce := func() ([]string, error) {
		if clientErr != nil {
			return nil, clientErr
		}
		return client.QuiesceRuntime(ctx)
	}
	resume := func() error {
		if clientErr != nil {
			return clientErr
		}
		rctx, cancel := context.WithTimeout(context.Background(), embedderResumeTimeout)
		defer cancel()
		return client.ResumeRuntime(rctx)
	}
	extract := func() error { return extractVoiceRuntimeArchive(archivePath, assetName, destRoot) }
	return extractEmbedderRuntimeQuiescing(runtime.GOOS, quiesce, resume, extract)
}

// extractEmbedderRuntimeQuiescing runs extract, first quiescing the running
// daemon's bundled llama-server sidecars on Windows so an open handle on
// embedder/bin/*.dll (libomp140) does not block the in-place replacement. On
// other platforms a running binary can be overwritten freely (inode semantics),
// so it extracts directly — no needless sidecar bounce.
//
// A quiesce failure (daemon down, or an older daemon lacking the capability) is
// non-fatal: it falls back to a direct extract, and BUG 1 keeps a still-locked
// extract from bricking the upgrade. Resume always runs when a quiesce succeeded,
// even if the extract fails, so a failed upgrade never strands the sidecars down.
func extractEmbedderRuntimeQuiescing(
	goos string,
	quiesce func() ([]string, error),
	resume func() error,
	extract func() error,
) error {
	if goos == "windows" {
		if quiesced, err := quiesce(); err != nil {
			cmdutil.PrintNote("could not pause bundled sidecars to replace the embedder runtime (%v); extracting directly", err)
		} else {
			if len(quiesced) > 0 {
				cmdutil.PrintNote("paused bundled sidecars (%s) to replace the embedder runtime in place", strings.Join(quiesced, ", "))
			}
			defer func() {
				if rErr := resume(); rErr != nil {
					cmdutil.PrintNote("failed to resume bundled sidecars (%v); they auto-resume shortly or on the next daemon restart", rErr)
				}
			}()
		}
	}
	return extract()
}
