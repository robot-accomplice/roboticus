package pipeline

// Intent represents a classified user intent.
type Intent string

const (
	IntentQuestion Intent = "question"
	IntentCommand  Intent = "command"
	IntentCreative Intent = "creative"
	IntentAnalysis Intent = "analysis"
	IntentChat     Intent = "chat"

	// Expanded semantic intents (Wave 8, #70).
	IntentModelIdentity   Intent = "model_identity"
	IntentAcknowledgement Intent = "acknowledgement"
	IntentFinancialAction Intent = "financial_action"
	IntentCreativeWriting Intent = "creative_writing"
	IntentCodeGeneration  Intent = "code_generation"
	IntentSystemAdmin     Intent = "system_admin"
	IntentCurrentEvents   Intent = "current_events"
	IntentDelegation      Intent = "delegation"
	// IntentSubagentQuery is a QUESTION about subagents (what exists, what they can do, how
	// delegation works). It exists as its own centroid so command-versus-question decides the
	// nearest exemplar: the embedder groups by topic, so without it every subagent question
	// landed in IntentDelegation (2026-10-01, introspection_discovery).
	IntentSubagentQuery    Intent = "subagent_query"
	IntentMemoryQuery      Intent = "memory_query"
	IntentFileOperation    Intent = "file_operation"
	IntentWebSearch        Intent = "web_search"
	IntentScheduling       Intent = "scheduling"
	IntentMathCalculation  Intent = "math_calculation"
	IntentTranslation      Intent = "translation"
	IntentSummarization    Intent = "summarization"
	IntentDebug            Intent = "debug"
	IntentExplanation      Intent = "explanation"
	IntentRolePlay         Intent = "role_play"
	IntentImageGeneration  Intent = "image_generation"
	IntentDataExtraction   Intent = "data_extraction"
	IntentConversation     Intent = "conversation"
	IntentFeedback         Intent = "feedback"
	IntentNavigation       Intent = "navigation"
	IntentConfiguration    Intent = "configuration"
	IntentHealthCheck      Intent = "health_check"
	IntentPluginInvocation Intent = "plugin_invocation"
	IntentToolUse          Intent = "tool_use"
	IntentSecurityAudit    Intent = "security_audit"
	IntentDocumentation    Intent = "documentation"
	IntentRefactoring      Intent = "refactoring"
	IntentTesting          Intent = "testing"
)
