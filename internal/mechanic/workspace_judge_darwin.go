//go:build darwin

package mechanic

import (
	"os"
	"syscall"
)

// sfDataless is Darwin's SF_DATALESS flag (<sys/stat.h>, 0x40000000), set on
// iCloud Drive / FileProvider placeholders whose bytes are evicted to the cloud.
// Opening or reading a dataless file synchronously triggers cloud hydration and
// can block a directory walk for minutes.
const sfDataless = 0x40000000

func isCloudPlaceholder(fi os.FileInfo) bool {
	if fi == nil {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st != nil && (st.Flags&sfDataless) != 0
}
