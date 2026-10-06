//go:build !windows

package core

// shouldRetryRename is always false off Windows.
//
// POSIX rename(2) onto an open destination SUCCEEDS -- the open handle keeps reading the old inode
// -- so a rename failure here is always a real defect (bad path, full disk, crossed devices) and
// must surface immediately. Retrying it would hide a genuine fault.
func shouldRetryRename(error) bool { return false }
