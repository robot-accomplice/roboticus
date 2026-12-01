package guards

// GuardSetPreset selects which guard chain to apply.
type GuardSetPreset int

const (
	GuardSetFull   GuardSetPreset = iota // All guards (10)
	GuardSetStream                       // Reduced set for SSE (6)
	GuardSetNone                         // No guards
)
