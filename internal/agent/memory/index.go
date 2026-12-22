package memory

// MemoryTier classifies memory entries by their lifecycle stage.
type MemoryTier int

const (
	TierWorking      MemoryTier = iota // Active session context
	TierEpisodic                       // Event-based memories
	TierSemantic                       // Distilled knowledge
	TierProcedural                     // Tool/skill statistics
	TierRelationship                   // Entity relationship graph
)

// String returns the tier name.
func (t MemoryTier) String() string {
	switch t {
	case TierWorking:
		return "working"
	case TierEpisodic:
		return "episodic"
	case TierSemantic:
		return "semantic"
	case TierProcedural:
		return "procedural"
	case TierRelationship:
		return "relationship"
	default:
		return "unknown"
	}
}
