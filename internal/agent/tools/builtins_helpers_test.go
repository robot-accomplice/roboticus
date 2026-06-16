// Code organization: test file split by responsibility (~500-line cap).
package tools

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
)

// mockFS is an in-memory filesystem for testing tools.
type mockFS struct {
	files map[string][]byte
	dirs  map[string][]fs.DirEntry
}

func newMockFS() *mockFS {
	return &mockFS{files: make(map[string][]byte), dirs: make(map[string][]fs.DirEntry)}
}
func (m *mockFS) ReadFile(path string) ([]byte, error) {
	if data, ok := m.files[path]; ok {
		return data, nil
	}
	return nil, os.ErrNotExist
}
func (m *mockFS) WriteFile(path string, data []byte, _ os.FileMode) error {
	m.files[path] = data
	return nil
}
func (m *mockFS) MkdirAll(_ string, _ os.FileMode) error { return nil }
func (m *mockFS) ReadDir(path string) ([]fs.DirEntry, error) {
	if entries, ok := m.dirs[path]; ok {
		return entries, nil
	}
	return nil, os.ErrNotExist
}
func (m *mockFS) Stat(path string) (fs.FileInfo, error) {
	if _, ok := m.files[path]; ok {
		return nil, nil // simplified
	}
	return nil, os.ErrNotExist
}
func (m *mockFS) Glob(_ string) ([]string, error)                           { return nil, nil }
func (m *mockFS) OpenFile(_ string, _ int, _ os.FileMode) (*os.File, error) { return nil, nil }
func (m *mockFS) Walk(_ string, _ filepath.WalkFunc) error                  { return nil }

// mockRunner records commands instead of executing them.
type mockRunner struct {
	stdout []byte
	stderr []byte
	err    error
	calls  []string
}

func (m *mockRunner) Run(_ context.Context, name string, args []string, _ string, _ []string) ([]byte, []byte, error) {
	m.calls = append(m.calls, name+" "+joinArgs(args))
	return m.stdout, m.stderr, m.err
}

func joinArgs(args []string) string {
	s := ""
	for _, a := range args {
		s += a + " "
	}
	return s
}
