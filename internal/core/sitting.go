package core

import "time"

// SittingGap is the pause that ends a sitting. Within a sitting the operator refers back freely
// ("send it", "there are errors in it"), so its history reaches the model verbatim; only an
// earlier sitting is split by topic and summarized. Memory curation uses the same sitting as the
// context of an episode summary. Measured on the local instance (2026-12-07): pauses inside one
// conversation reached 33 minutes, while dormant sessions paused for hours.
const SittingGap = time.Hour
