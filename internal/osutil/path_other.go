//go:build !windows

package osutil

// longPathForm has nothing to do off Windows: 8.3 short names do not exist there.
func longPathForm(string) (string, bool) { return "", false }

// dosPathForms has nothing to add off Windows: the 8.3 short-name equivalence class does not
// exist there.
func dosPathForms(string) []string { return nil }
