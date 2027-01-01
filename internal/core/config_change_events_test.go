// config_change_events_test.go: tests for the config change event stream,
// persistent audit trail, and lifecycle integration hooks.
package core

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/events"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeDBExecer implements DBExecer for testing.
type fakeDBExecer struct {
	mu sync.Mutex
	kv map[string]string
}

func (f *fakeDBExecer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	if f.kv == nil {
		f.kv = make(map[string]string)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(args) >= 2 {
		f.kv[fmt.Sprintf("%v", args[0])] = fmt.Sprintf("%v", args[1])
	}
	return nil, nil
}

func TestConfigChangeStore_RecordAndRecent(t *testing.T) {
	store := NewConfigChangeStore(nil, 5)

	rec1 := ConfigChangeRecord{
		Timestamp: 1000,
		Source:    SourceFilePoll,
		Status:    events.StatusApplied,
		Fields:    []string{"agent"},
		Applied:   []string{"agent.log_level"},
	}
	rec2 := ConfigChangeRecord{
		Timestamp: 2000,
		Source:    SourceHTTPPatch,
		Status:    events.StatusRolledBack,
		Fields:    []string{"cors"},
		Error:     "reloader mock rejected change",
	}

	store.Record(rec1)
	store.Record(rec2)

	recent := store.Recent(0)
	require.Len(t, recent, 2)
	assert.Equal(t, SourceHTTPPatch, recent[0].Source)
	assert.Equal(t, events.StatusRolledBack, recent[0].Status)
	assert.Equal(t, SourceFilePoll, recent[1].Source)
	assert.Equal(t, events.StatusApplied, recent[1].Status)

	recent = store.Recent(1)
	require.Len(t, recent, 1)
	assert.Equal(t, SourceHTTPPatch, recent[0].Source)
}

func TestConfigChangeStore_RingBufferEviction(t *testing.T) {
	store := NewConfigChangeStore(nil, 3)
	for i := 0; i < 10; i++ {
		store.Record(ConfigChangeRecord{Timestamp: int64(i), Source: SourceHTTPPatch, Status: events.StatusApplied})
	}
	recent := store.Recent(0)
	require.Len(t, recent, 3)
	assert.Equal(t, int64(9), recent[0].Timestamp)
	assert.Equal(t, int64(7), recent[2].Timestamp)
}

// A nil store must absorb calls instead of panicking, and must report that it holds
// nothing.
//
// Encodes WHY the return value is asserted rather than the call merely being made:
// the store is optional, so every caller reaches these methods on a nil receiver in
// normal operation. Calling them and checking nothing would pass just as happily if
// Recent started returning fabricated rows, which is the failure that would actually
// mislead a caller.
func TestConfigChangeStore_NilSafe(t *testing.T) {
	var nilStore *ConfigChangeStore
	nilStore.Record(ConfigChangeRecord{})
	if got := nilStore.Recent(0); got != nil {
		t.Fatalf("Recent on a nil store = %v, want nil: an absent store has no history to report", got)
	}
}

func TestLifecycle_ApplyParsed(t *testing.T) {
	dir := t.TempDir()
	setHome(t, dir)

	cfg := DefaultConfig()
	cfg.Agent.ID = "test-apply-parsed"
	cfg.Agent.Name = "apply-parsed-test"

	hub := events.NewHub()
	lc := NewConfigLifecycle(nil, hub)

	var applyCount atomic.Int32
	lc.Register("mock", &mockLifecycleReloader{
		fn: func(_ context.Context, old, next *Config) error {
			applyCount.Add(1)
			return nil
		},
		owns: []string{"agent.log_level"},
	})

	require.NoError(t, lc.ApplyParsed(context.Background(), &cfg, SourceHTTPPatch, "/tmp/test.toml"))

	require.NotNil(t, lc.Current())
	assert.Equal(t, "apply-parsed-test", lc.Current().Agent.Name)
	assert.Equal(t, int32(1), applyCount.Load())
}

func TestLifecycle_ApplyParsed_RollbackOnFailure(t *testing.T) {
	dir := t.TempDir()
	setHome(t, dir)

	first := DefaultConfig()
	first.Agent.ID = "test-id"
	first.Agent.Name = "first"

	second := DefaultConfig()
	second.Agent.ID = "test-id"
	second.Agent.Name = "second"

	var firstApply, secondApply atomic.Int32
	var firstRollback atomic.Int32

	hub := events.NewHub()
	lc := NewConfigLifecycle(nil, hub)

	lc.Register("first", &mockLifecycleReloader{
		fn: func(_ context.Context, old, next *Config) error {
			applying := old == nil || old.Agent.Name == ""
			if applying || (old.Agent.Name == "second" && next.Agent.Name == "first") {
				firstRollback.Add(1)
				return nil
			}
			firstApply.Add(1)
			return nil
		},
		owns: []string{"agent.name"},
	})

	lc.Register("second", &mockLifecycleReloader{
		fn: func(_ context.Context, old, next *Config) error {
			if old != nil && old.Agent.Name == "first" {
				secondApply.Add(1)
				return fmt.Errorf("second reloader rejects change")
			}
			return nil
		},
		owns: []string{"agent.log_level"},
	})

	// Apply first config.
	require.NoError(t, lc.ApplyParsed(context.Background(), &first, SourceHTTPPatch, ""))

	// Apply second, second reloader should reject and trigger rollback.
	err := lc.ApplyParsed(context.Background(), &second, SourceHTTPPatch, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "second reloader rejects change")

	// Current should still be the first config.
	require.NotNil(t, lc.Current())
	assert.Equal(t, "first", lc.Current().Agent.Name)
}

func TestLifecycle_ChangeStoreIntegration(t *testing.T) {
	dir := t.TempDir()
	setHome(t, dir)

	cfg := DefaultConfig()
	cfg.Agent.ID = "test-store-id"
	cfg.Agent.Name = "store-test"

	hub := events.NewHub()
	store := NewConfigChangeStore(nil, 100)
	lc := NewConfigLifecycle(nil, hub)
	lc.SetChangeStore(store)

	lc.Register("mock", &mockLifecycleReloader{
		fn:   func(_ context.Context, old, next *Config) error { return nil },
		owns: []string{"agent.log_level"},
	})

	require.NoError(t, lc.ApplyParsed(context.Background(), &cfg, SourceFilePoll, "/config/path"))
	recent := store.Recent(0)
	assert.Empty(t, recent, "initial apply with nil oldCfg should not emit")

	// Mutate a field the registered reloader OWNS. Changing one it does not own is
	// recorded as restart_required, which is a different outcome than the live-apply
	// this case exists to cover.
	cfg2 := cfg
	cfg2.Agent.LogLevel = "debug"
	require.NoError(t, lc.ApplyParsed(context.Background(), &cfg2, SourceHTTPPatch, "/config/path"))

	recent = store.Recent(0)
	require.Len(t, recent, 1)
	assert.Equal(t, SourceHTTPPatch, recent[0].Source)
	assert.Equal(t, events.StatusApplied, recent[0].Status)
	assert.Contains(t, recent[0].Fields, "agent")
}

func TestLifecycle_ChangeStoreIntegration_Failure(t *testing.T) {
	dir := t.TempDir()
	setHome(t, dir)

	cfg := DefaultConfig()
	cfg.Agent.ID = "test-fail-id"
	cfg.Agent.Name = "fail-test"

	hub := events.NewHub()
	store := NewConfigChangeStore(nil, 100)
	lc := NewConfigLifecycle(nil, hub)
	lc.SetChangeStore(store)

	lc.Register("rejector", &mockLifecycleReloader{
		fn: func(_ context.Context, old, next *Config) error {
			return fmt.Errorf("always rejects")
		},
		owns: []string{"agent.log_level"},
	})

	err := lc.ApplyParsed(context.Background(), &cfg, SourceRawWrite, "/bad/config")
	require.Error(t, err)

	recent := store.Recent(0)
	require.Len(t, recent, 1)
	assert.Equal(t, SourceRawWrite, recent[0].Source)
	assert.Equal(t, events.StatusRolledBack, recent[0].Status)
	assert.Contains(t, recent[0].Error, "always rejects")
}

func TestConfigChangeStore_PersistsToDB(t *testing.T) {
	db := &fakeDBExecer{kv: make(map[string]string)}
	store := NewConfigChangeStore(db, 100)

	store.Record(ConfigChangeRecord{
		Timestamp:       5000,
		Source:          SourceRepair,
		Status:          events.StatusPartiallyApplied,
		Fields:          []string{"memory", "agent"},
		Applied:         []string{"agent.log_level"},
		RestartRequired: []string{"memory.working_budget"},
		SourceFile:      "/home/.roboticus/roboticus.toml",
	})

	db.mu.Lock()
	found := false
	for k := range db.kv {
		if len(k) > 10 {
			found = true
			break
		}
	}
	db.mu.Unlock()
	assert.True(t, found, "record should be persisted in the fake DB")
}

// mockLifecycleReloader implements ComponentConfigReloader for testing.
type mockLifecycleReloader struct {
	fn   func(context.Context, *Config, *Config) error
	owns []string
}

func (m *mockLifecycleReloader) ApplyConfig(ctx context.Context, old, next *Config) error {
	if m.fn != nil {
		return m.fn(ctx, old, next)
	}
	return nil
}

func (m *mockLifecycleReloader) OwnedConfigFields() []string {
	if m.owns != nil {
		return m.owns
	}
	return []string{"agent.log_level"}
}

func TestSetConfigChangeSourceValidValues(t *testing.T) {
	assert.Equal(t, ConfigChangeSource("file_poll"), SourceFilePoll)
	assert.Equal(t, ConfigChangeSource("http_patch"), SourceHTTPPatch)
	assert.Equal(t, ConfigChangeSource("raw_write"), SourceRawWrite)
	assert.Equal(t, ConfigChangeSource("repair"), SourceRepair)
	assert.Equal(t, ConfigChangeSource("set_config"), SourceSetConfig)
}

func TestEventEmitToChangeStoreEdgeCases(t *testing.T) {
	store := NewConfigChangeStore(nil, 100)
	lc := NewConfigLifecycle(nil, nil)
	lc.SetChangeStore(store)

	lc.emitConfigChangeEvent("", events.ConfigChangePayload{
		Timestamp: time.Now().Unix(),
		Status:    events.StatusValidationFailed,
		Error:     "test error",
		Fields:    []string{"agent"},
	}, SourceFilePoll, "")
	lc.emitConfigChangeEvent("", events.ConfigChangePayload{
		Timestamp: time.Now().Unix(),
		Status:    events.StatusApplied,
		Applied:   []string{"agent.log_level"},
	}, SourceFilePoll, "")

	// Newest first, which is what Recent(n) means: truncating to n would otherwise
	// hand back the n OLDEST records under a name that promises the opposite.
	recent := store.Recent(0)
	require.Len(t, recent, 2)
	assert.Equal(t, events.StatusApplied, recent[0].Status)
	assert.Equal(t, events.StatusValidationFailed, recent[1].Status)
}

// A ConfigChangeFailed record has to say WHICH step failed. Four call sites reach
// emitError (config_file_read, config_reload, file_revert_failure, rollback_failure) and
// before the stage was carried they were indistinguishable once written: the audit trail
// the dashboard reads said only that something failed.
//
// The second assertion is the one that stops the obvious wrong fix. The stage was briefly
// passed as the path argument, which lands in SourceFile, a field documented as the config
// file that was the target. None of these failures has a target file, so an operator would
// have read "source_file: rollback_failure" as a filename.
func TestEmitError_RecordsTheStageAndClaimsNoSourceFile(t *testing.T) {
	store := NewConfigChangeStore(nil, 100)
	lc := NewConfigLifecycle(nil, nil)
	lc.SetChangeStore(store)

	lc.emitError(events.StageRollbackFailure, "restoring the previous config failed")

	recent := store.Recent(0)
	require.Len(t, recent, 1)
	rec := recent[0]

	assert.Equal(t, events.StatusRolledBack, rec.Status)
	assert.Equal(t, events.StageRollbackFailure, rec.FailureStage,
		"the failing stage must survive into the audit record, or the failure sites are "+
			"indistinguishable in it")
	assert.Equal(t, "restoring the previous config failed", rec.Error,
		"Error stays the message. The stage is structured state and belongs in its own "+
			"field, not concatenated into prose a reader would have to parse back out")
	assert.Empty(t, rec.SourceFile,
		"SourceFile is the config file that was the target; a lifecycle stage is not a path, "+
			"and the dashboard renders this field as one")
}

// Every failure event names which step failed. This is the class gate, not a site check:
// emitFailure takes the stage as a required argument so a new failure site cannot compile
// without deciding what failed, and this test catches the remaining hole, which is someone
// calling emitConfigChangeEvent with a failure type directly and bypassing the helper.
//
// It exists because the site-by-site version of this fix was tried first and would have
// covered exactly the sites that were visible on the day. A protection applied where the
// author is looking cannot see its siblings.
func TestFailureEventsAlwaysNameTheirStage(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(".")
	require.NoError(t, err)

	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		require.NoError(t, err)

		for i, line := range strings.Split(string(src), "\n") {
			if !strings.Contains(line, "emitConfigChangeEvent(events.Config") {
				continue
			}
			if strings.Contains(line, "Failed") {
				t.Errorf("%s:%d emits a failure event directly:\n\t%s\n\n"+
					"Failure events go through emitFailure, which takes the stage as a required\n"+
					"argument. Emitting one here produces an audit record that says something\n"+
					"failed without saying which step, which is what the record carried before.",
					name, i+1, strings.TrimSpace(line))
			}
		}
	}
}

func TestNewConfigChangeStore_NegativeMaxRows(t *testing.T) {
	store := NewConfigChangeStore(nil, -1)
	assert.NotNil(t, store)
	assert.Equal(t, 100, store.maxRows, "negative maxRows should default to 100")
}

// setHome already exists in home_isolation_test.go; this package shares one
// definition so both files redirect the home directory the same way.
