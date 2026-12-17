package session

// AssembledContext is the token breakdown of the request the context builder assembled for this
// turn: the budget it assembled against and what each band cost after every trim, yield and
// eviction. The builder is the one owner of these counts; the turn's context snapshot and trace
// read them here, so they never re-estimate the request from the raw session.
type AssembledContext struct {
	Budget        int
	SystemTokens  int // system prompt, grounding, lessons and the trailing overlay
	MemoryTokens  int
	ToolTokens    int // kept tool schemas and the tool catalog
	HistoryTokens int
	HistoryDepth  int // user and assistant messages kept in the request
}

// SetAssembledContext records the turn's first assembly. Later builds of the same turn (tool
// rounds) keep the first, as the prompt inventory does.
func (s *Session) SetAssembledContext(a AssembledContext) {
	if s.assembled == nil {
		s.assembled = &a
	}
}

// AssembledContext returns the turn's first assembly, or false before any build.
func (s *Session) AssembledContext() (AssembledContext, bool) {
	if s.assembled == nil {
		return AssembledContext{}, false
	}
	return *s.assembled, true
}

// ResetAssembledContext clears the record at the start of a turn's inference.
func (s *Session) ResetAssembledContext() { s.assembled = nil }
