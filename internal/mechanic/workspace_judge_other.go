//go:build !darwin

package mechanic

import "os"

func isCloudPlaceholder(os.FileInfo) bool {
	return false
}
