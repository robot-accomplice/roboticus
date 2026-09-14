// Code organization: part of package hostresources, split from sampler.go: the
// verdict half. sampler.go collects machine state; this decides what it means for
// a measurement taken under it.

package hostresources

import "fmt"

// Contention thresholds. Each is the level at which a measurement taken on this
// host stops describing the thing being measured and starts describing the host.
//
// They are deliberately generous. The point is not to flag a busy machine, it is
// to catch the case where a result is worthless: a Qwen3-30B benchmark run at
// load 43 with swap at 97% produced an average quality of 0.716 and two
// delegation rows that timed out at ~890s, and nothing in the report said the
// host had been thrashing. Numbers like that get compared against a quiet-host
// baseline months later by someone who was not there.
const (
	// ContendedSwapPercent: once the swap file is this full the host is paging to
	// keep up, and inference latency measures disk rather than the model.
	ContendedSwapPercent = 50.0
	// ContendedMemoryPercent: memory this tight means the next allocation evicts
	// something that will be faulted straight back in.
	ContendedMemoryPercent = 90.0
	// ContendedLoadPerCPU: run-queue depth per core. Above this, work is waiting
	// for a core rather than running on one, so wall-clock timings include queueing
	// that has nothing to do with the model.
	ContendedLoadPerCPU = 2.0
)

// Contention is the verdict on whether a measurement taken under this snapshot
// can be trusted, with the reasons that decided it.
type Contention struct {
	// Contended is true when at least one threshold was breached.
	Contended bool `json:"contended"`
	// Reasons names each breach in operator-readable form. Empty when not
	// contended, and never a bare boolean: "the host was busy" is not actionable,
	// "swap 97.3% of capacity" is.
	Reasons []string `json:"reasons,omitempty"`
}

// AssessContention decides whether measurements taken under this snapshot are
// interpretable. cpuCount is the core count used to scale load; a non-positive
// value skips the load check rather than inventing a divisor.
//
// An EMPTY snapshot returns not-contended with a reason recorded. The absence of
// evidence must not read as evidence of a quiet host, but it also must not fail a
// run that simply could not sample.
func AssessContention(s Snapshot, cpuCount int) Contention {
	if s.Empty() {
		return Contention{Reasons: []string{"no host snapshot was collected, so contention is unknown"}}
	}
	var reasons []string
	if s.SwapUsedPercent > ContendedSwapPercent {
		reasons = append(reasons, fmt.Sprintf("swap %.1f%% of capacity (threshold %.0f%%): the host is paging",
			s.SwapUsedPercent, ContendedSwapPercent))
	}
	if s.MemoryUsedPercent > ContendedMemoryPercent {
		reasons = append(reasons, fmt.Sprintf("memory %.1f%% used (threshold %.0f%%)",
			s.MemoryUsedPercent, ContendedMemoryPercent))
	}
	if cpuCount > 0 && s.Load1 > float64(cpuCount)*ContendedLoadPerCPU {
		reasons = append(reasons, fmt.Sprintf("load %.1f across %d cores (threshold %.1f): work is queueing for a core",
			s.Load1, cpuCount, float64(cpuCount)*ContendedLoadPerCPU))
	}
	return Contention{Contended: len(reasons) > 0, Reasons: reasons}
}

// WorstContention folds many snapshots into one verdict, keeping the reasons from
// the WORST moment rather than the first or the average.
//
// A run is only as trustworthy as its most contended moment: averaging hides a
// thrash that invalidated a handful of rows, and taking the first sample misses a
// host that degraded partway through, which is exactly what happened when a
// co-resident session started up mid-run.
func WorstContention(snapshots []Snapshot, cpuCount int) Contention {
	var worst Contention
	for _, s := range snapshots {
		c := AssessContention(s, cpuCount)
		if c.Contended && len(c.Reasons) > len(worst.Reasons) {
			worst = c
		} else if c.Contended && !worst.Contended {
			worst = c
		}
	}
	return worst
}
