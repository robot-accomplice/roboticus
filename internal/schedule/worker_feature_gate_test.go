package schedule

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"roboticus/internal/configstate"
	"roboticus/internal/testutil"
)

// fakeGate reports a fixed list of missing keys per feature.
type fakeGate struct {
	missing map[string][]string
	err     error
}

func (g *fakeGate) FeatureReady(_ context.Context, feature string) ([]string, error) {
	return g.missing[feature], g.err
}

func insertGatedJob(t *testing.T, w *CronWorker, id, feature string) {
	t.Helper()
	if _, err := w.store.ExecContext(context.Background(),
		`INSERT INTO cron_jobs (id, name, agent_id, schedule_kind, schedule_expr, schedule_every_ms, payload_json, enabled, requires_feature)
		 VALUES (?, ?, 'a1', 'interval', '', 100, '{}', 1, ?)`, id, "gated-"+id, feature); err != nil {
		t.Fatal(err)
	}
}

func captureWarnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := log.Logger
	log.Logger = zerolog.New(&buf)
	t.Cleanup(func() { log.Logger = prev })
	return &buf
}

// A job that declares requires_feature must not run while the feature has an unset setting, and
// the operator must be told which key is missing. Once the key is set the same job runs.
func TestCronWorkerTick_GatedJobBlockedUntilFeatureReady(t *testing.T) {
	store := testutil.TempStore(t)
	ran := 0
	w := NewCronWorker(store, "inst", time.Second,
		CronExecutorFunc(func(context.Context, *CronJob) error { ran++; return nil }), nil)
	gate := &fakeGate{missing: map[string][]string{"linear_sync": {"linear.team_id", "linear.api_key"}}}
	w.SetFeatureGate(gate)
	insertGatedJob(t, w, "j1", "linear_sync")
	logs := captureWarnings(t)

	w.tick(context.Background())
	if ran != 0 {
		t.Fatal("job ran while its feature had unset settings")
	}
	for _, want := range []string{"linear_sync", "linear.team_id", "linear.api_key"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("warning does not name %q: %s", want, logs.String())
		}
	}

	gate.missing = nil
	w.tick(context.Background())
	if ran != 1 {
		t.Fatalf("job did not run once the feature was ready (ran=%d)", ran)
	}
}

// RunJobNow is a second way to run a job. It must honor the gate and return an error that names
// the missing key, so the dashboard and REST callers can show it.
func TestRunJobNow_GatedJobReturnsBlockedError(t *testing.T) {
	store := testutil.TempStore(t)
	ran := 0
	w := NewCronWorker(store, "inst", time.Second,
		CronExecutorFunc(func(context.Context, *CronJob) error { ran++; return nil }), nil)
	w.SetFeatureGate(&fakeGate{missing: map[string][]string{"f": {"a.key"}}})
	insertGatedJob(t, w, "j1", "f")

	err := w.RunJobNow(context.Background(), "j1")
	var blocked *FeatureBlockedError
	if !errors.As(err, &blocked) || !strings.Contains(err.Error(), "a.key") {
		t.Fatalf("want FeatureBlockedError naming a.key, got %v", err)
	}
	if ran != 0 {
		t.Fatal("blocked job executed")
	}
}

// A gated job must fail closed: with no gate wired, or a gate that errors, the job does not run.
// Running it would execute work whose required settings may be unset.
func TestCronWorker_GatedJobFailsClosed(t *testing.T) {
	for name, gate := range map[string]FeatureGate{
		"nil gate":   nil,
		"gate error": &fakeGate{err: errors.New("db down")},
	} {
		t.Run(name, func(t *testing.T) {
			store := testutil.TempStore(t)
			ran := 0
			w := NewCronWorker(store, "inst", time.Second,
				CronExecutorFunc(func(context.Context, *CronJob) error { ran++; return nil }), nil)
			if gate != nil {
				w.SetFeatureGate(gate)
			}
			insertGatedJob(t, w, "j1", "f")
			w.tick(context.Background())
			if ran != 0 {
				t.Fatal("gated job ran without a usable gate")
			}
		})
	}
}

// A job with no requires_feature is unaffected by the gate.
func TestCronWorkerTick_UngatedJobIgnoresGate(t *testing.T) {
	store := testutil.TempStore(t)
	ran := 0
	w := NewCronWorker(store, "inst", time.Second,
		CronExecutorFunc(func(context.Context, *CronJob) error { ran++; return nil }), nil)
	w.SetFeatureGate(&fakeGate{err: errors.New("must not be consulted")})
	insertTestJob(t, store, "plain")
	if _, err := store.ExecContext(context.Background(), `UPDATE cron_jobs SET schedule_every_ms = 100 WHERE id = 'plain'`); err != nil {
		t.Fatal(err)
	}
	w.tick(context.Background())
	if ran != 1 {
		t.Fatalf("ungated job did not run (ran=%d)", ran)
	}
}

// A job whose requires_feature no manifest declares must not run on a tick, even with the real gate.
func TestCronWorkerTick_UndeclaredFeatureJobDoesNotRun(t *testing.T) {
	store := testutil.TempStore(t)
	ran := 0
	w := NewCronWorker(store, "inst", time.Second,
		CronExecutorFunc(func(context.Context, *CronJob) error { ran++; return nil }), nil)
	w.SetFeatureGate(configstate.NewFeatureGate(store, nil))
	insertGatedJob(t, w, "j1", "linear_snyc")
	w.tick(context.Background())
	if ran != 0 {
		t.Fatal("job with an undeclared feature ran")
	}
}
