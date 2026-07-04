package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"roboticus/internal/mechanic"
)

// countingJudge records how many times the real (LLM-backed) classifier is invoked,
// so the cache's job — one LLM call per distinct file identity — is observable.
type countingJudge struct {
	calls   int
	verdict mechanic.FileVerdict
	err     error
}

func (c *countingJudge) ClassifyFile(context.Context, mechanic.FileEvidence) (mechanic.FileVerdict, error) {
	c.calls++
	return c.verdict, c.err
}

// The recorded flood: the maintenance heartbeat re-judged the SAME stable files via
// the LLM every ~60s, saturating the single serial local slot (63 deadline-timeouts in
// 11 min; a user turn stretched to 296s). The cache must collapse that to ONE LLM call
// per distinct file identity, re-judge only when the file actually changes, and never
// cache an error (fail-safe retry).
func TestCachingWorkspaceJudge(t *testing.T) {
	base := mechanic.FileEvidence{RelPath: "notes/scratch.md", SizeBytes: 100, ModTime: time.Unix(1000, 0)}

	t.Run("stable file is classified once across cycles", func(t *testing.T) {
		inner := &countingJudge{verdict: mechanic.FileVerdict{Classification: mechanic.VerdictDetritus, Confidence: 0.9}}
		j := cachingWorkspaceJudge{inner: inner, cache: &workspaceJudgeVerdictCache{verdicts: map[string]mechanic.FileVerdict{}}}
		for cycle := 0; cycle < 5; cycle++ { // five heartbeats over the same file
			v, err := j.ClassifyFile(context.Background(), base)
			if err != nil || v.Classification != mechanic.VerdictDetritus {
				t.Fatalf("cycle %d: got %+v err %v", cycle, v, err)
			}
		}
		if inner.calls != 1 {
			t.Errorf("a stable file must hit the LLM once, got %d calls", inner.calls)
		}
	})

	t.Run("a changed file (new mtime/size) is re-judged", func(t *testing.T) {
		inner := &countingJudge{verdict: mechanic.FileVerdict{Classification: mechanic.VerdictWorkingFile}}
		cache := &workspaceJudgeVerdictCache{verdicts: map[string]mechanic.FileVerdict{}}
		j := cachingWorkspaceJudge{inner: inner, cache: cache}
		_, _ = j.ClassifyFile(context.Background(), base)
		edited := base
		edited.ModTime = time.Unix(2000, 0) // the operator edited the file
		_, _ = j.ClassifyFile(context.Background(), edited)
		resized := base
		resized.SizeBytes = 200
		_, _ = j.ClassifyFile(context.Background(), resized)
		if inner.calls != 3 {
			t.Errorf("each distinct (path,size,mtime) must be judged; got %d calls, want 3", inner.calls)
		}
	})

	t.Run("errors are not cached (fail-safe retry)", func(t *testing.T) {
		inner := &countingJudge{err: errors.New("judge timeout")}
		j := cachingWorkspaceJudge{inner: inner, cache: &workspaceJudgeVerdictCache{verdicts: map[string]mechanic.FileVerdict{}}}
		_, err1 := j.ClassifyFile(context.Background(), base)
		_, err2 := j.ClassifyFile(context.Background(), base)
		if err1 == nil || err2 == nil {
			t.Fatal("expected the judge error to propagate")
		}
		if inner.calls != 2 {
			t.Errorf("an errored classification must retry next cycle, not stick; got %d calls", inner.calls)
		}
	})
}
