package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/events"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestConfigParser_ParseBytes_Valid asserts the default parser correctly
// unmarshals, validates, and normalizes a minimal valid config.
func TestConfigParser_ParseBytes_Valid(t *testing.T) {
	p := NewConfigParser(nil, nil)
	result := p.ParseBytes([]byte(`
agent.name = "test-agent"
agent.id = "test-id"
`), "test")

	require.False(t, result.Failed(), "expected valid parse: %v", result.Err)
	require.NotNil(t, result.Config)
	assert.Equal(t, "test-agent", result.Config.Agent.Name)
	assert.Equal(t, "test-id", result.Config.Agent.ID)
	assert.Equal(t, "test", result.Source)
}

// TestConfigParser_ParseBytes_InvalidTOML asserts that invalid TOML fails
// and the error is wrapped with context.
func TestConfigParser_ParseBytes_InvalidTOML(t *testing.T) {
	p := NewConfigParser(nil, nil)
	result := p.ParseBytes([]byte(`agent.name = `), "test")

	require.True(t, result.Failed())
	assert.ErrorIs(t, result.Err, ErrConfig)        // wrapped under the validation path
	assert.Contains(t, result.Err.Error(), "parse") // stage label
}

// TestConfigParser_ParseBytes_ValidationFailure asserts that a syntactically
// valid but semantically invalid config (e.g. missing required field) fails
// at the validation stage and still returns the parsed (invalid) config.
func TestConfigParser_ParseBytes_ValidationFailure(t *testing.T) {
	p := NewConfigParser(nil, nil)
	result := p.ParseBytes([]byte("agent.name = \"\"\nagent.id = \"\"\n"), "test")

	require.True(t, result.Failed())
	assert.ErrorIs(t, result.Err, ErrConfig)
	assert.Contains(t, result.Err.Error(), "validate")
	// The parsed config is still returned for inspection (log/diagnose).
	require.NotNil(t, result.Config, "failed parse must still return the parsed config")
}

// TestConfigParser_ParseBytes_CustomValidator asserts a custom validator
// wired through SetValidator is called instead of Config.Validate().
func TestConfigParser_ParseBytes_CustomValidator(t *testing.T) {
	p := NewConfigParser(nil, nil)
	called := false
	p.SetValidator(func(cfg *Config) error {
		called = true
		if cfg.Agent.Name == "" {
			return fmt.Errorf("custom: name required")
		}
		return nil
	})

	// Valid according to custom validator.
	result := p.ParseBytes([]byte(`agent.name = "test"`), "test")
	require.False(t, result.Failed())
	assert.True(t, called)

	// Invalid according to custom validator. The name must be blanked EXPLICITLY:
	// DefaultConfig seeds Agent.Name with "roboticus", so empty input parses to a
	// config the validator accepts and the case would assert nothing.
	called = false
	result2 := p.ParseBytes([]byte(`agent.name = ""`), "test")
	require.True(t, result2.Failed())
	assert.True(t, called)
	assert.Contains(t, result2.Err.Error(), "custom")
}

// TestConfigParser_ParseFile_NotFound asserts that a missing file returns
// default config with ErrNotFound, not a hard error.
func TestConfigParser_ParseFile_NotFound(t *testing.T) {
	dir := t.TempDir()
	p := NewConfigParser(nil, nil)
	result := p.ParseFile(filepath.Join(dir, "nonexistent.toml"))

	assert.True(t, result.Failed())
	assert.ErrorIs(t, result.Err, ErrNotFound)
	require.NotNil(t, result.Config, "default config must be returned for missing file")
	// Default config paths should be normalized (tilde-expanded -> real home).
	// Check prefix rather than Contains because Windows 8.3 short paths (e.g. RUNNER~1) contain '~'.
	assert.False(t, strings.HasPrefix(result.Config.Agent.Workspace, "~"), "workspace %q should have leading tilde expanded", result.Config.Agent.Workspace)
}

// TestConfigParser_ParseFile_Success asserts a valid file is parsed, validated,
// normalized, and the result carries the content hash.
func TestConfigParser_ParseFile_Success(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")
	require.NoError(t, os.WriteFile(path, []byte(`
agent.name = "file-agent"
agent.id = "test-id"
`), 0o644))

	p := NewConfigParser(nil, nil)
	result := p.ParseFile(path)

	require.False(t, result.Failed(), "expected valid parse: %v", result.Err)
	require.NotNil(t, result.Config)
	assert.Equal(t, "file-agent", result.Config.Agent.Name)
	assert.Equal(t, path, result.Source)
	assert.NotZero(t, result.Hash, "content hash must be set")
	assert.False(t, result.LoadedAt.IsZero(), "LoadedAt must be set")

	// Verify the hash is deterministic.
	result2 := p.ParseFile(path)
	assert.Equal(t, result.Hash, result2.Hash, "same file content must produce same hash")
}

// TestConfigParser_ParseFile_InvalidFile asserts a file with invalid TOML
// fails and wraps the error with the file path.
func TestConfigParser_ParseFile_InvalidFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.toml")
	require.NoError(t, os.WriteFile(path, []byte("[[broken"), 0o644))

	p := NewConfigParser(nil, nil)
	result := p.ParseFile(path)

	assert.True(t, result.Failed())
	assert.Contains(t, result.Err.Error(), path)
}

// TestConfigParser_ParseFile_NotReadable asserts a non-readable file
// (e.g. directory) fails with a read error.
func TestConfigParser_ParseFile_NotReadable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dir_is_not_a_file")
	require.NoError(t, os.Mkdir(path, 0o755))

	p := NewConfigParser(nil, nil)
	result := p.ParseFile(path)

	assert.True(t, result.Failed())
	assert.Contains(t, result.Err.Error(), "read config")
}

// TestConfigParser_MarshalRoundTrip asserts that marshal and parse are
// inverses: marshal a config, parse the output, and the round-tripped
// config preserves key fields.
func TestConfigParser_MarshalRoundTrip(t *testing.T) {
	p := NewConfigParser(nil, nil)
	original := DefaultConfig()
	original.Agent.Name = "round-trip-test"
	original.Agent.ID = "test-id"

	data, err := p.Marshal(&original)
	require.NoError(t, err)

	result := p.ParseBytes(data, "round-trip")
	require.False(t, result.Failed(), "round-trip parse: %v", result.Err)
	require.NotNil(t, result.Config)
	assert.Equal(t, "round-trip-test", result.Config.Agent.Name)
}

// TestConfigParser_ParseFileWithEvents_ValidationFailure asserts that
// ParseFileWithEvents emits a ConfigValidateFailed event when validation fails.
func TestConfigParser_ParseFileWithEvents_ValidationFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "invalid.toml")
	require.NoError(t, os.WriteFile(path, []byte("agent.name = \"\"\nagent.id = \"\"\n"), 0o644))

	hub := events.NewHub()
	gotEvent := make(chan events.ConfigChangePayload, 1)
	hub.SubscribeFunc(events.ConfigValidateFailed, func(ctx context.Context, e events.Event) error {
		if p, ok := e.Payload.(events.ConfigChangePayload); ok {
			gotEvent <- p
		}
		return nil
	})

	p := NewConfigParser(nil, nil)
	oldCfg := &Config{Agent: AgentConfig{Name: "old", ID: "old-id"}}
	result := p.ParseFileWithEvents(context.Background(), path, hub, oldCfg)

	assert.True(t, result.Failed())

	select {
	case event := <-gotEvent:
		assert.Equal(t, events.StatusValidationFailed, event.Status)
		assert.NotNil(t, event.OldSnapshot, "old config must be in event")
		assert.NotNil(t, event.NewSnapshot, "parsed (invalid) config must be in event")
	default:
		t.Fatal("expected ConfigValidateFailed event but none was emitted")
	}
}

// TestConfigParser_ParseFileWithEvents_NoEventOnSuccess asserts that no
// validate-failed event is emitted for a valid config.
func TestConfigParser_ParseFileWithEvents_NoEventOnSuccess(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "valid.toml")
	require.NoError(t, os.WriteFile(path, []byte(`
agent.name = "valid-agent"
agent.id = "test-id"
`), 0o644))

	hub := events.NewHub()
	gotEvent := make(chan events.ConfigChangePayload, 1)
	hub.SubscribeFunc(events.ConfigValidateFailed, func(ctx context.Context, e events.Event) error {
		if p, ok := e.Payload.(events.ConfigChangePayload); ok {
			gotEvent <- p
		}
		return nil
	})

	p := NewConfigParser(nil, nil)
	result := p.ParseFileWithEvents(context.Background(), path, hub, nil)

	assert.False(t, result.Failed())

	select {
	case <-gotEvent:
		t.Fatal("unexpected ConfigValidateFailed event for valid config")
	default:
		// Good, no event.
	}
}

// TestConfigParser_ParseFileWithEvents_NilHubDoesNotPanic asserts that
// the convenience wrapper tolerates a nil hub.
func TestConfigParser_ParseFileWithEvents_NilHubDoesNotPanic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "valid.toml")
	require.NoError(t, os.WriteFile(path, []byte(`
agent.name = "test"
agent.id = "test-id"
`), 0o644))

	p := NewConfigParser(nil, nil)
	result := p.ParseFileWithEvents(context.Background(), path, nil, nil)
	assert.False(t, result.Failed())
	require.NotNil(t, result.Config)
	assert.Equal(t, "test", result.Config.Agent.Name)
}

// TestConfigParser_ParseBytes_NilHubDoesNotPanic asserts that the byte
// convenience wrapper tolerates a nil hub.
func TestConfigParser_ParseBytes_NilHubDoesNotPanic(t *testing.T) {
	p := NewConfigParser(nil, nil)
	result := p.ParseBytesWithEvents(context.Background(), []byte(`
agent.name = "test"
agent.id = "test-id"
`), "test", nil, nil)
	assert.False(t, result.Failed())
	require.NotNil(t, result.Config)
	assert.Equal(t, "test", result.Config.Agent.Name)
}

// TestConfigParser_ParseFile_HashUnchanged asserts that parsing the same file
// twice yields the same hash, establishing the contract the watcher relies on
// for deterministic content-based change detection.
func TestConfigParser_ParseFile_HashUnchanged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")
	content := []byte("agent.name = \"hash-test\"\nagent.id = \"hash-id\"\n")
	require.NoError(t, os.WriteFile(path, content, 0o644))

	p := NewConfigParser(nil, nil)
	r1 := p.ParseFile(path)
	r2 := p.ParseFile(path)

	assert.Equal(t, r1.Hash, r2.Hash, "deterministic hash")
}

// TestConfigParser_ParseFile_HashChanges asserts that different content yields
// different hashes.
func TestConfigParser_ParseFile_HashChanges(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")

	p := NewConfigParser(nil, nil)

	require.NoError(t, os.WriteFile(path, []byte("agent.name = \"v1\"\nagent.id = \"id\"\n"), 0o644))
	r1 := p.ParseFile(path)

	require.NoError(t, os.WriteFile(path, []byte("agent.name = \"v2\"\nagent.id = \"id\"\n"), 0o644))
	r2 := p.ParseFile(path)

	assert.NotEqual(t, r1.Hash, r2.Hash, "different content must produce different hashes")
}

// TestConfigParser_ConcurrentSafety asserts that the parser is safe for
// concurrent reads from multiple goroutines.
func TestConfigParser_ConcurrentSafety(t *testing.T) {
	p := NewConfigParser(nil, nil)
	done := make(chan struct{})
	for i := 0; i < 20; i++ {
		go func() {
			result := p.ParseBytes([]byte(`
agent.name = "concurrent"
agent.id = "concurrent-id"
`), "concurrent")
			if result.Failed() {
				t.Errorf("concurrent parse failed: %v", result.Err)
			}
			done <- struct{}{}
		}()
	}
	for i := 0; i < 20; i++ {
		<-done
	}
}

// TestConfigParser_CustomMarshaler tests that injecting a custom marshaler
// through NewConfigParser works.
func TestConfigParser_CustomMarshaler(t *testing.T) {
	customUnmarshal := func(data []byte, v any) error {
		return errors.New("custom unmarshaler called")
	}
	p := NewConfigParser(customUnmarshal, nil)
	result := p.ParseBytes([]byte("key = \"value\""), "test")
	assert.True(t, result.Failed())
	assert.Contains(t, result.Err.Error(), "custom unmarshaler")
}

// TestConfigParser_SetValidatorConcurrent asserts SetValidator and ParseBytes
// are safe for concurrent use (SetValidator holds a write lock; ParseBytes
// holds a read lock).
func TestConfigParser_SetValidatorConcurrent(t *testing.T) {
	p := NewConfigParser(nil, nil)
	done := make(chan struct{}, 10)
	for i := 0; i < 10; i++ {
		go func() {
			p.SetValidator(func(cfg *Config) error { return nil })
			result := p.ParseBytes([]byte("agent.name = \"x\"\n"), "test")
			if result.Failed() {
				t.Errorf("unexpected failure: %v", result.Err)
			}
			done <- struct{}{}
		}()
	}
	for i := 0; i < 10; i++ {
		<-done
	}
}

// TestConfigParser_ParseResult_Failed_NonFailedResult asserts that a result
// with warnings but no error reports Failed() == false.
func TestConfigParser_ParseResult_Failed_NonFailedResult(t *testing.T) {
	p := NewConfigParser(nil, nil)
	result := p.ParseBytes([]byte(`
agent.name = "ok"
agent.id = "ok-id"
`), "test")
	assert.False(t, result.Failed())
}

// TestConfigParser_ParseResult_Failed_NilConfig asserts that a nil-Config
// result with an error reports Failed() true.
func TestConfigParser_ParseResult_Failed_NilConfig(t *testing.T) {
	r := &ParseResult{Err: errors.New("something broke")}
	assert.True(t, r.Failed())
}

// TestConfigParser_WarningsCarried asserts that the Warnings field is
// populated by the parser when applicable (advisory retention floor).
func TestConfigParser_WarningsCarried(t *testing.T) {
	// The parser doesn't currently produce warnings; this test asserts the
	// field is structurally present and testable. When educateRetentionWindows
	// is integrated into the parse pipeline (future), this test will validate
	// that warnings flow through ParseResult.
	p := NewConfigParser(nil, nil)
	result := p.ParseBytes([]byte(`
agent.name = "warn-test"
agent.id = "warn-id"
`), "test")
	assert.Empty(t, result.Warnings)
	assert.False(t, result.Failed())
}
