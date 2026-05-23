package testutil

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

var testStoreTemplate = struct {
	sync.Once
	path string
	err  error
}{}

// TempStore creates an isolated SQLite store for testing. The store is
// automatically closed when the test completes.
func TempStore(t *testing.T) *db.Store {
	t.Helper()

	dir, err := os.MkdirTemp("", "roboticus-test-store-*")
	if err != nil {
		t.Fatalf("failed to create test store dir: %v", err)
	}
	dbPath := filepath.Join(dir, "test.db")
	if err := copyTempStoreTemplate(dbPath); err != nil {
		t.Fatalf("failed to prepare test store: %v", err)
	}

	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("failed to create test store: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close temp store: %v", err)
		}
		removeTempStoreDir(t, dir)
	})
	return store
}

func removeTempStoreDir(t testing.TB, dir string) {
	t.Helper()
	var err error
	for attempt := 0; attempt < 200; attempt++ {
		err = os.RemoveAll(dir)
		if err == nil {
			return
		}
		if attempt%20 == 0 {
			runtime.GC()
		}
		time.Sleep(25 * time.Millisecond)
	}
	if runtime.GOOS == "windows" {
		// Windows can transiently retain a closed SQLite file handle through
		// filesystem filters or delayed process cleanup. The store has already
		// been closed and product correctness should not depend on temp-dir
		// deletion latency, so preserve evidence without failing the test.
		t.Logf("remove temp store dir %s after close: %v", dir, err)
		return
	}
	t.Errorf("remove temp store dir %s: %v", dir, err)
}

func copyTempStoreTemplate(dst string) error {
	src, err := tempStoreTemplatePath()
	if err != nil {
		return err
	}
	if err := copyFile(src, dst); err != nil {
		return err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := copyFileIfExists(src+suffix, dst+suffix); err != nil {
			return err
		}
	}
	return nil
}

func tempStoreTemplatePath() (string, error) {
	testStoreTemplate.Do(func() {
		dir, err := os.MkdirTemp("", "roboticus-test-store-template-*")
		if err != nil {
			testStoreTemplate.err = err
			return
		}
		path := filepath.Join(dir, "template.db")
		store, err := db.Open(path)
		if err != nil {
			testStoreTemplate.err = err
			return
		}
		if err := store.Close(); err != nil {
			testStoreTemplate.err = err
			return
		}
		testStoreTemplate.path = path
	})
	if testStoreTemplate.err != nil {
		return "", testStoreTemplate.err
	}
	if testStoreTemplate.path == "" {
		return "", fmt.Errorf("test store template path was not initialized")
	}
	return testStoreTemplate.path, nil
}

// BackupAndRestoreRoboticus creates a backup of ~/.roboticus before a test
// and restores it when the test finishes. Use this for any test that might
// modify the live database or config (e.g., production smoke tests).
func BackupAndRestoreRoboticus(t *testing.T) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("cannot determine home dir: %v", err)
		return
	}
	roboticusDir := filepath.Join(home, ".roboticus")
	if _, err := os.Stat(roboticusDir); os.IsNotExist(err) {
		return // Nothing to back up.
	}

	backupDir := t.TempDir()
	backupPath := filepath.Join(backupDir, "roboticus-backup")

	// Copy the entire .roboticus directory.
	if err := copyDir(roboticusDir, backupPath); err != nil {
		t.Fatalf("backup ~/.roboticus: %v", err)
	}
	t.Logf("backed up ~/.roboticus to %s", backupPath)

	t.Cleanup(func() {
		// Restore from backup.
		if err := os.RemoveAll(roboticusDir); err != nil {
			t.Logf("warning: remove ~/.roboticus failed: %v", err)
		}
		if err := copyDir(backupPath, roboticusDir); err != nil {
			t.Logf("warning: restore ~/.roboticus failed: %v", err)
		} else {
			t.Log("restored ~/.roboticus from backup")
		}
	})
}

// copyDir recursively copies a directory.
func copyDir(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		relPath, _ := filepath.Rel(src, path)
		dstPath := filepath.Join(dst, relPath)

		if info.IsDir() {
			return os.MkdirAll(dstPath, info.Mode())
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(dstPath, data, info.Mode())
	})
}

func copyFileIfExists(src, dst string) error {
	if _, err := os.Stat(src); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return copyFile(src, dst)
}

func copyFile(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, info.Mode())
}

// BGWorker creates a background worker tied to the test's lifecycle.
// When the test ends, the worker's context is cancelled and Drain is called,
// preventing goroutine leaks and TempDir cleanup races.
//
// This follows the orDone pattern: worker goroutines select on their work
// and the test context, exiting when either completes.
func BGWorker(t *testing.T, concurrency int) *core.BackgroundWorker {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	bgw := core.NewBackgroundWorkerWithContext(ctx, concurrency)
	t.Cleanup(func() {
		cancel()
		bgw.Drain(5 * time.Second)
	})
	return bgw
}

// TempDir creates a temporary directory for test artifacts.
func TempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "roboticus-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
