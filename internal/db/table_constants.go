package db

// Canonical SQLite table names referenced across multiple repositories,
// retention registries, hygiene sweeps, and schema migrations.
const (
	tableEpisodicMemory   = "episodic_memory"
	tableSemanticMemory   = "semantic_memory"
	tableProceduralMemory = "procedural_memory"
	tableKnowledgeFacts   = "knowledge_facts"
	tableSessionMessages  = "session_messages"
	tablePipelineTraces   = "pipeline_traces"
	tableTurnDiagnostics  = "turn_diagnostics"
	tableExerciseResults  = "exercise_results"
	tableApprovalRequests = "approval_requests"
)
