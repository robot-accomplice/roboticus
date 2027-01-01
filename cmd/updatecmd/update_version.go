// Code organization: this file is part of package updatecmd, split from
// update.go by responsibility to honor the ~500-line file cap.

package updatecmd

import "roboticus/internal/version"

// Version comparison lives in internal/version so app installs share it.
var (
	normalizeVersion = version.Normalize
	isDevBuild       = version.IsDevBuild
	compareVersions  = version.Compare
)
