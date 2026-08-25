//go:build !windows

package browser

// dosPathForms has nothing to add off Windows: the 8.3 short-name equivalence class does not
// exist there.
func dosPathForms(string) []string { return nil }
