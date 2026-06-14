package memory

import (
	"context"
	"testing"
	"time"
)

func TestRunTierRetrievalJobs_ParallelAndDeterministic(t *testing.T) {
	jobs := []tierRetrievalJob{
		{SubgoalIndex: 0, TargetIndex: 0, Question: "first", Target: RetrievalTarget{Tier: TierSemantic}},
		{SubgoalIndex: 0, TargetIndex: 1, Question: "second", Target: RetrievalTarget{Tier: TierEpisodic}},
		{SubgoalIndex: 1, TargetIndex: 0, Question: "third", Target: RetrievalTarget{Tier: TierProcedural}},
	}
	delays := map[string]time.Duration{
		"first":  140 * time.Millisecond,
		"second": 20 * time.Millisecond,
		"third":  70 * time.Millisecond,
	}

	fetch := func(_ context.Context, job tierRetrievalJob) []Evidence {
		time.Sleep(delays[job.Question])
		return []Evidence{{Content: job.Question}}
	}

	// Measure the parallel fan-out and a SEQUENTIAL baseline of the same jobs,
	// then compare them as a RATIO rather than against an absolute wall-clock
	// bound. An absolute ms ceiling flakes under `-race` / CPU contention; a
	// ratio is load-invariant because both measurements inflate proportionally
	// under the same load. Best-of-N drops scheduler noise. Pattern mirrors
	// internal/agent/injection_test.go's scaling-ratio test.
	parallelOnce := func() time.Duration {
		start := time.Now()
		results := runTierRetrievalJobs(context.Background(), jobs, fetch)
		elapsed := time.Since(start)
		if got, want := len(results), len(jobs); got != want {
			t.Fatalf("results len = %d, want %d", got, want)
		}
		return elapsed
	}
	sequentialOnce := func() time.Duration {
		start := time.Now()
		for _, job := range jobs {
			_ = fetch(context.Background(), job)
		}
		return time.Since(start)
	}

	bestParallel, bestSequential := time.Hour, time.Hour
	for i := 0; i < 5; i++ {
		if d := parallelOnce(); d < bestParallel {
			bestParallel = d
		}
		if d := sequentialOnce(); d < bestSequential {
			bestSequential = d
		}
	}

	// True fan-out runs in ~max(delay)=140ms; sequential is ~230ms. Parallel must
	// be meaningfully faster than sequential — well under 0.75x even allowing for
	// scheduling overhead. If the jobs ran serially the ratio would be ~1.0.
	if ratio := float64(bestParallel) / float64(bestSequential); ratio > 0.75 {
		t.Fatalf("parallel/sequential ratio = %.2f (parallel=%v sequential=%v), want < 0.75 — fan-out is not concurrent", ratio, bestParallel, bestSequential)
	}

	// Order preservation proves correctness independent of timing; run once more
	// and check the router order survives the concurrent fetch.
	results := runTierRetrievalJobs(context.Background(), jobs, fetch)
	gotOrder := []string{
		results[0].Question,
		results[1].Question,
		results[2].Question,
	}
	wantOrder := []string{"first", "second", "third"}
	for i := range wantOrder {
		if gotOrder[i] != wantOrder[i] {
			t.Fatalf("result[%d] question = %q, want %q (router order must be preserved after concurrent fetch)", i, gotOrder[i], wantOrder[i])
		}
	}
}
