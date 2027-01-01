package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/events"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockReloader records calls and reports success/failure on demand.
type mockReloader struct {
	applyCount atomic.Int32
	accept     bool
	owns       []string
}

// OwnedConfigFields reports what this reloader claims to live-apply. Defaults to agent.log_level
// so existing tests exercise a realistic single-knob owner.
func (m *mockReloader) OwnedConfigFields() []string {
	if m.owns == nil {
		return []string{"agent.log_level"}
	}
	return m.owns
}

func (m *mockReloader) ApplyConfig(ctx context.Context, old, next *Config) error {
	m.applyCount.Add(1)
	if !m.accept {
		return errors.New("mock reloader rejected change")
	}
	return nil
}

// writeConfigAtomic writes content to a WATCHED config path atomically (temp
// file + rename) so one logical change produces exactly ONE mtime transition at
// the destination. A direct os.WriteFile (truncate, then write) produces two,
// and the mtime-poll watcher can legitimately observe both, or read the file
// mid-write, under race/coverage slowdown on a loaded CI runner, double-firing
// reloaders and breaking exactly-once / skip-invalid assertions. Real config
// writers land changes atomically as well. Every write to a path the watcher is
// polling must go through this helper.
// It delegates to atomicWriteFile, the production writer, rather than reimplementing temp+rename.
// The duplicate did the same thing on POSIX and a DIFFERENT thing on Windows, where renaming onto a
// path another handle holds open returns "Access is denied" -- and the watcher's own poll holds it
// open with os.ReadFile. So the copy raced the watcher and went red intermittently on CI while the
// production writer, which now retries that errno, would not have. Delegating inherits the retry and
// keeps the test exercising the same code path the daemon uses.
func writeConfigAtomic(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, atomicWriteFile(path, []byte(content), 0o644))
}

// newWatcherForTest builds a watcher whose poll loop is guaranteed to be drained
// before the harness removes the directory it watches.
//
// Registering the stop as cleanup is what makes it reliable: t.Cleanup runs LIFO
// and t.TempDir registered its RemoveAll first, so the loop is always stopped
// before the removal starts. Without it a rejected reload's file-level revert
// can recreate the config file mid-RemoveAll and the package fails with
// "directory not empty" -- observed under -race, with the recreated 21KB file
// still on disk afterwards. Every watcher test goes through here so the next one
// added inherits the drain instead of rediscovering this.
func newWatcherForTest(t *testing.T, path string, hub *events.Hub) *ConfigWatcher {
	t.Helper()
	w := NewConfigWatcher(path, hub)
	t.Cleanup(w.Stop)
	return w
}

// writeTestConfig writes a minimal valid TOML config to the given path.
func writeTestConfig(t *testing.T, path, name string) {
	t.Helper()
	writeConfigAtomic(t, path, `
agent.name = "`+name+`"
agent.id = "test-id"
`)
}

func TestAgentEmptyTableFailsValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	require.NoError(t, os.WriteFile(path, []byte("agent.id = \"\"\nagent.name = \"\"\n"), 0o644))

	// Loading now REJECTS an invalid config rather than handing back something the
	// caller must remember to validate: the parser runs parse → validate → normalize
	// as one pipeline, so there is no longer a window in which an unvalidated config
	// is in a caller's hands.
	_, err := LoadConfigFromFile(path)
	require.Error(t, err, "an empty [agent] table must not load")
	assert.ErrorIs(t, err, ErrConfig)
}

func TestConfigWatcher_ReloadAfterFileChange(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "roboticus.toml")
	writeTestConfig(t, cfgPath, "test-agent")

	hub := events.NewHub()
	w := newWatcherForTest(t, cfgPath, hub)
	w.PollInterval(50 * time.Millisecond)

	reloader := &mockReloader{accept: true}
	w.Register("mock", reloader)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	require.NoError(t, w.Load(ctx))

	// Give the poll loop time to load and settle.
	time.Sleep(200 * time.Millisecond)

	before := reloader.applyCount.Load()

	// Modify the config file to trigger a reload.
	writeTestConfig(t, cfgPath, "test-agent-2")

	// Poll until the reload lands, rather than guessing a fixed sleep that
	// flakes under load on slow/CI runners.
	assert.Eventually(t, func() bool {
		return reloader.applyCount.Load() > before
	}, 10*time.Second, 20*time.Millisecond,
		"expected applyCount to increase after config file change")
}

func TestConfigWatcher_RollbackOnReloaderFailure(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "roboticus.toml")
	writeTestConfig(t, cfgPath, "test-agent")

	hub := events.NewHub()
	w := newWatcherForTest(t, cfgPath, hub)
	w.PollInterval(50 * time.Millisecond)

	first := &mockReloader{accept: true}
	second := &mockReloader{accept: true}
	w.Register("first", first)
	w.Register("second", second)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	require.NoError(t, w.Load(ctx))

	time.Sleep(200 * time.Millisecond)

	second.accept = false

	// Trigger file change.
	writeTestConfig(t, cfgPath, "test-agent-3")

	// first: initial load (1) + reload-apply (1) + rollback-apply (i.e.,
	// ApplyConfig(swapped)) (1) = 3. second: initial load (1) +
	// reload-apply-that-fails (1) = 2. Poll for the post-reload counts instead
	// of a fixed sleep that flakes under load.
	assert.Eventually(t, func() bool {
		return first.applyCount.Load() == 3 && second.applyCount.Load() == 2
	}, 10*time.Second, 20*time.Millisecond,
		"first reloader applied then rolled back (3); second called once and failed (2)")
}

func TestConfigWatcher_ValidationFailureSkipsReloaders(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "roboticus.toml")
	writeTestConfig(t, cfgPath, "test-agent")

	hub := events.NewHub()
	w := newWatcherForTest(t, cfgPath, hub)
	w.PollInterval(50 * time.Millisecond)

	reloader := &mockReloader{accept: true}
	w.Register("mock", reloader)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	require.NoError(t, w.Load(ctx))

	time.Sleep(200 * time.Millisecond)

	// Write invalid config (atomically, it is a watched path): clear required
	// agent identity fields.
	writeConfigAtomic(t, cfgPath, "agent.id = \"\"\nagent.name = \"\"\n")

	time.Sleep(400 * time.Millisecond)

	// applyCount should still be 1 (only initial load was applied).
	assert.Equal(t, int32(1), reloader.applyCount.Load(),
		"reloader should not be called for an invalid config")
}

func TestConfigWatcher_ValidateThenApply(t *testing.T) {
	// Verify that Validate is called before reloaders, so invalid changes
	// never reach components even if they match the file mtime.
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "roboticus.toml")
	writeTestConfig(t, cfgPath, "test-agent")

	hub := events.NewHub()

	// Track events.
	gotValidateFailed := make(chan struct{}, 1)
	hub.SubscribeFunc(events.ConfigValidateFailed, func(ctx context.Context, e events.Event) error {
		gotValidateFailed <- struct{}{}
		return nil
	})

	w := newWatcherForTest(t, cfgPath, hub)
	w.PollInterval(50 * time.Millisecond)

	reloader := &mockReloader{accept: true}
	w.Register("mock", reloader)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	require.NoError(t, w.Load(ctx))

	time.Sleep(200 * time.Millisecond)

	// Write invalid config (atomically, it is a watched path): clear required
	// agent identity fields.
	writeConfigAtomic(t, cfgPath, "agent.id = \"\"\nagent.name = \"\"\n")

	select {
	case <-gotValidateFailed:
		// Good, validation failed event was emitted.
	case <-time.After(10 * time.Second):
		t.Fatal("expected ConfigValidateFailed event but got none")
	}

	assert.Equal(t, int32(1), reloader.applyCount.Load(),
		"reloader should not be called after validation failure")
}

func TestConfigWatcher_CurrentReturnsLatest(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "roboticus.toml")
	writeTestConfig(t, cfgPath, "v1")

	hub := events.NewHub()
	w := newWatcherForTest(t, cfgPath, hub)
	w.PollInterval(50 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	require.NoError(t, w.Load(ctx))

	// Initial config must be available via Current().
	cur := w.Current()
	require.NotNil(t, cur)
	assert.Equal(t, "v1", cur.Agent.Name)
	assert.Equal(t, "test-id", cur.Agent.ID)

	writeTestConfig(t, cfgPath, "v2")

	assert.Eventually(t, func() bool {
		c := w.Current()
		return c != nil && c.Agent.Name == "v2"
	}, 10*time.Second, 20*time.Millisecond,
		"Current() should reflect the last successfully applied config")
}

// TestConfigWatcher_DetectsContentChangeWithUnchangedMtime pins the fix for a
// windows-latest CI flake (2026-07-09): the poll loop compared file mtime, so two
// writes sharing a coarse-granularity mtime tick (common on Windows) were invisible
// and the config never reloaded (TestConfigWatcher_CurrentReturnsLatest failed with
// "Condition never satisfied"). Detection must be content-based: a changed file with
// an UNCHANGED mtime must still reload. This reproduces that condition
// deterministically on any OS by forcing v2 to reuse v1's exact mtime.
func TestConfigWatcher_DetectsContentChangeWithUnchangedMtime(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "roboticus.toml")
	writeTestConfig(t, cfgPath, "v1")

	// Pin v1's mtime so we can force v2 to reuse it exactly.
	fixed := time.Now().Add(-time.Hour).Truncate(time.Second)
	require.NoError(t, os.Chtimes(cfgPath, fixed, fixed))

	hub := events.NewHub()
	w := newWatcherForTest(t, cfgPath, hub)
	w.PollInterval(20 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	require.NoError(t, w.Load(ctx))
	require.Equal(t, "v1", w.Current().Agent.Name)

	// Atomically replace the file with v2 at the SAME mtime as v1: rename preserves
	// the source inode's mtime, so no transient newer mtime is ever observable and
	// only a content check can detect this change.
	tmp := cfgPath + ".next"
	require.NoError(t, os.WriteFile(tmp, []byte("agent.name = \"v2\"\nagent.id = \"test-id\"\n"), 0o644))
	require.NoError(t, os.Chtimes(tmp, fixed, fixed))
	require.NoError(t, os.Rename(tmp, cfgPath))

	assert.Eventually(t, func() bool {
		c := w.Current()
		return c != nil && c.Agent.Name == "v2"
	}, 5*time.Second, 20*time.Millisecond,
		"watcher must detect a content change even when the file mtime is unchanged")
}

func TestConfigWatcher_WatchSeedsWithoutInitialApply(t *testing.T) {
	// Watch is the daemon wiring entry point: the boot path has already
	// loaded the config (with viper overlays) and constructed every
	// subsystem from it, so Watch must NOT re-read the file or re-apply
	// reloaders, only seed Current() and start polling for changes.
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "roboticus.toml")
	writeTestConfig(t, cfgPath, "boot-agent")

	hub := events.NewHub()
	w := newWatcherForTest(t, cfgPath, hub)
	w.PollInterval(50 * time.Millisecond)

	reloader := &mockReloader{accept: true}
	w.Register("mock", reloader)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	seed := DefaultConfig()
	seed.Agent.ID = "test-id"
	seed.Agent.Name = "boot-agent-with-overlays"
	w.Watch(ctx, &seed)

	time.Sleep(200 * time.Millisecond)

	// No initial apply: the daemon already built subsystems from the seed.
	assert.Equal(t, int32(0), reloader.applyCount.Load(),
		"Watch must not re-apply the boot config")
	require.NotNil(t, w.Current())
	assert.Equal(t, "boot-agent-with-overlays", w.Current().Agent.Name,
		"Current() must reflect the seeded boot config, not a file re-read")

	// A real file change takes over as the live source of truth.
	writeTestConfig(t, cfgPath, "reloaded-agent")

	assert.Eventually(t, func() bool {
		c := w.Current()
		return reloader.applyCount.Load() == 1 && c != nil && c.Agent.Name == "reloaded-agent"
	}, 10*time.Second, 20*time.Millisecond,
		"file change after Watch must apply reloaders exactly once and update Current()")
}

func TestConfigWatcher_EmptyFilePathDefaults(t *testing.T) {
	// NewConfigWatcher should not panic with zero-value file path.
	hub := events.NewHub()
	w := newWatcherForTest(t, "", hub)
	assert.NotNil(t, w)
	assert.Equal(t, 5*time.Second, w.pollDelay)
}

func TestConfigWatcher_DoubleRegister(t *testing.T) {
	hub := events.NewHub()
	w := newWatcherForTest(t, "/tmp/test.toml", hub)

	w.Register("foo", &mockReloader{accept: true})
	assert.Equal(t, 1, len(w.lifecycle.reloaders))

	// Register same name again, allowed but becomes separate entry.
	w.Register("foo", &mockReloader{accept: true})
	assert.Equal(t, 2, len(w.lifecycle.reloaders))

	// Register nil should be ignored.
	w.Register("bar", nil)
	assert.Equal(t, 2, len(w.lifecycle.reloaders))

	// Register empty name should be ignored.
	w.Register("", &mockReloader{accept: true})
	assert.Equal(t, 2, len(w.lifecycle.reloaders))
}

func TestConfigWatcher_EventOnSuccessfulReload(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "roboticus.toml")
	writeTestConfig(t, cfgPath, "test-agent")

	hub := events.NewHub()

	gotApplied := make(chan events.ConfigChangePayload, 1)
	hub.SubscribeFunc(events.ConfigChanged, func(ctx context.Context, e events.Event) error {
		if p, ok := e.Payload.(events.ConfigChangePayload); ok {
			gotApplied <- p
		}
		return nil
	})

	w := newWatcherForTest(t, cfgPath, hub)
	w.PollInterval(50 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	require.NoError(t, w.Load(ctx))

	time.Sleep(200 * time.Millisecond)

	writeTestConfig(t, cfgPath, "test-agent-2")

	select {
	case p := <-gotApplied:
		// This test registers NO reloader and changes agent.name, which nothing live-applies.
		// It previously asserted StatusApplied -- i.e. it encoded the H7 defect as the expected
		// behaviour: the watcher claiming it had applied a change that in fact needed a restart.
		// The honest report for an unowned change is restart_required.
		assert.Equal(t, events.StatusRestartRequired, p.Status,
			"a change no registered reloader owns must be reported restart-required, not applied")
		assert.Contains(t, p.RestartRequired, "agent.name")
		assert.Empty(t, p.Applied, "nothing was live-applied, so nothing may be claimed as applied")
		assert.NotEmpty(t, p.Fields)
		assert.NotNil(t, p.NewSnapshot)
		assert.NotNil(t, p.OldSnapshot)
	case <-time.After(10 * time.Second):
		t.Fatal("expected ConfigChanged event after successful reload")
	}
}

func TestChangedFields(t *testing.T) {
	a := DefaultConfig()
	b := DefaultConfig()
	b.Agent.Name = "modified"

	fields := changedFields(&a, &b)
	assert.Contains(t, fields, "agent")

	// Unchanged, empty slice.
	c := DefaultConfig()
	fields = changedFields(&a, &c)
	assert.Empty(t, fields)

	// Nil safety.
	assert.Nil(t, changedFields(nil, &a))
	assert.Nil(t, changedFields(&a, nil))
	assert.Nil(t, changedFields(nil, nil))
}

// TestReload_ReportsOnlyWhatItActuallyApplied pins H7: the daemon must not report success it
// did not deliver.
//
// The watcher used to emit StatusApplied listing every CHANGED section, while exactly ONE
// reloader was registered (agent.log_level). So an operator tightening cors.allowed_origins was
// told "applied" and kept serving the old origins until they happened to restart, a false
// recorded state about a SECURITY control, which is the worst place to be optimistic.
//
// Ownership is asserted at LEAF granularity on purpose: a reloader owning agent.log_level must
// NOT be able to claim agent.workspace changed beside it.
func TestReload_ReportsOnlyWhatItActuallyApplied(t *testing.T) {
	old := DefaultConfig()
	next := DefaultConfig()
	next.Agent.LogLevel = "debug"                               // owned -> genuinely applied
	next.CORS.AllowedOrigins = []string{"https://evil.example"} // NOT owned -> needs restart
	next.Agent.Workspace = "/tmp/elsewhere"                     // in the SAME section as the owned knob, still not owned

	changed := changedLeafPaths(&old, &next)
	applied, restartRequired := partitionByOwnership(changed, []string{"agent.log_level"})

	assert.Equal(t, []string{"agent.log_level"}, applied,
		"only the knob a reloader genuinely applies may be reported as applied")
	assert.Contains(t, restartRequired, "cors.allowed_origins",
		"a changed security control with no reloader MUST be reported restart-required, not applied")
	assert.Contains(t, restartRequired, "agent.workspace",
		"owning agent.log_level must not let a reloader claim its section-mates")
}

// TestOwnedConfigFields_CannotClaimASectionItDoesNotApply guards the ownership semantics
// themselves: a prefix claim covers its children, so declaring a section is a real commitment to
// reconstruct the whole thing. This is the lever that makes an over-claim visible in review.
func TestOwnedConfigFields_PrefixClaimCoversChildren(t *testing.T) {
	changed := []string{"cors.allowed_origins", "cors.max_age_seconds", "agent.log_level"}
	applied, restartRequired := partitionByOwnership(changed, []string{"cors"})

	assert.ElementsMatch(t, []string{"cors.allowed_origins", "cors.max_age_seconds"}, applied)
	assert.Equal(t, []string{"agent.log_level"}, restartRequired)
}
