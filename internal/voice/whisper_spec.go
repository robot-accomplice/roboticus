package voice

import "roboticus/internal/core"

// WhisperSpec is core.WhisperSpec under this package's name. It is a type ALIAS,
// not a defined type: voice.WhisperSpec and core.WhisperSpec are the same type, so
// there is one struct, one IsConfigured, and nothing that can drift. The type lives
// in core because core's config validator must answer "is this sidecar usably
// pinned?" and core cannot import voice; the alias keeps the sidecar code in this
// package reading in its own vocabulary.
type WhisperSpec = core.WhisperSpec
