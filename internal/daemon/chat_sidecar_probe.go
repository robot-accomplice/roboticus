// Code organization: GPU serve-probe window sizing for the bundled chat host,
// split from chat_sidecar.go (~500-line cap). Tested by chat_sidecar_probe_test.go.
package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// chatGenerationProbeRetryInterval spaces generation-readiness retries after
// /health first passes: short enough to serve promptly once the model is ready,
// long enough not to hammer a still-loading server. The number of retries is not
// fixed -- retryUntilReady loops until the caller's serve-probe window cancels ctx.
const chatGenerationProbeRetryInterval = 3 * time.Second

// retryUntilReady runs probe repeatedly, spaced by interval, until it returns nil or
// ctx is cancelled. It is the generic readiness-poll behind the chat host's
// generation validation: a large model answers /health before it can generate, so a
// single probe races readiness; retrying validates it once it can actually generate.
// Returns ctx.Err wrapped with the last probe error when ctx ends first.
func retryUntilReady(ctx context.Context, interval time.Duration, probe func(context.Context) error) error {
	var lastErr error
	for {
		if err := probe(ctx); err == nil {
			return nil
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			if lastErr != nil {
				return fmt.Errorf("%w (last probe: %v)", ctx.Err(), lastErr)
			}
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}

// chatGPUProbeBaseWindow and chatGPUProbeSecondsPerGB bound how long the GPU (Vulkan) chat binary may
// take to load AND serve before the launcher gives up and falls back to the CPU binary. The window is
// only the backstop for "started but never serves" -- a working GPU short-circuits as soon as it serves
// and a broken one fails fast via the start-error path -- so it scales GENEROUSLY with the GGUF size: a
// large model (recorded strixfeind: a ~51GB GGUF) legitimately needs longer than the fixed 90s to load,
// and the old constant window spuriously dropped it to CPU.
const (
	chatGPUProbeBaseWindow   = 90 * time.Second // covers a cold 7-14B GPU load
	chatGPUProbeSecondsPerGB = 4 * time.Second  // extra allowance per GB of GGUF
)

// chatGPUProbeWindowFor scales the GPU serve-probe timeout with the model's byte size so a large model
// is not spuriously dropped to CPU for needing more than the base window to load.
func chatGPUProbeWindowFor(spec llm.GGUFSpec) time.Duration {
	window := chatGPUProbeBaseWindow
	if spec.Size > 0 {
		window += time.Duration(spec.Size/(1<<30)) * chatGPUProbeSecondsPerGB
	}
	return window
}

// chatGGUFShardRE matches a split-GGUF shard filename (foo-00001-of-00002.gguf),
// capturing the name prefix, this shard's index, and the total shard count.
var chatGGUFShardRE = regexp.MustCompile(`^(.*)-(\d{5})-of-(\d{5})\.gguf$`)

// chatGGUFOnDiskSize returns the on-disk byte size of the configured chat GGUF,
// used to backfill the probe window when the operator pinned a model override
// without declaring `size` (spec.Size == 0). Config is the only Size source
// otherwise, so a large local override would keep the base window and still
// spuriously CPU-fall-back — the recorded strixfeind GLM case. Returns 0 when
// the file cannot be stat'd (not yet provisioned / bad path), so the caller
// keeps the base window rather than guessing.
func chatGGUFOnDiskSize(cfg *core.Config, spec llm.GGUFSpec) int64 {
	return ggufSetSizeOnDisk(llm.BundledGGUFPath(cfg, spec))
}

// ggufSetSizeOnDisk returns the total byte size of a GGUF on disk, summing every
// shard of a split GGUF. llama.cpp loads a sharded model (foo-00001-of-00002.gguf
// together with its siblings) as one model, so only the full set reflects the
// GPU load cost the probe must cover; stat'ing just the first shard would
// under-count by ~half. path is the first shard, or the whole file for a
// single-file GGUF. Returns 0 when the file (or ANY shard of the set) is absent,
// so an incomplete set is never half-counted.
func ggufSetSizeOnDisk(path string) int64 {
	m := chatGGUFShardRE.FindStringSubmatch(filepath.Base(path))
	if m == nil {
		if fi, err := os.Stat(path); err == nil {
			return fi.Size()
		}
		return 0
	}
	dir, prefix, total := filepath.Dir(path), m[1], m[3]
	n, err := strconv.Atoi(total)
	if err != nil || n <= 0 {
		return 0
	}
	var sum int64
	for i := 1; i <= n; i++ {
		fi, statErr := os.Stat(filepath.Join(dir, fmt.Sprintf("%s-%05d-of-%s.gguf", prefix, i, total)))
		if statErr != nil {
			return 0
		}
		sum += fi.Size()
	}
	return sum
}
