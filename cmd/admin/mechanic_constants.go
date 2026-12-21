package admin

// Shared mechanic check IDs, statuses, and report detail keys.
const (
	mechanicStatusNeedsManualAction = "needs_manual_action"

	mechanicDomainMaintenance = "maintenance"

	mechanicDetailRepairRationale = "repair_rationale"
	mechanicDetailQuarantinedRows = "quarantined_rows"
	mechanicDetailRoutedVia       = "routed_via"
	mechanicDetailStaledRows      = "staled_rows"
	mechanicDetailPurgedRows      = "purged_rows"

	mechanicCheckDeadLetters                  = "dead_letters"
	mechanicCheckOrphanReactTraces            = "orphan_react_traces"
	mechanicCheckFalseCapabilityDenialMem     = "false_capability_denial_memories"
	mechanicCheckVolatileToolEventMem         = "volatile_tool_event_memories"
	mechanicCheckDerivedMemoryHygiene         = "derived_memory_hygiene"
	mechanicCheckSchemaRegistryReconcile      = "schema_registry_reconcile"
	mechanicCheckForeignIdentityResidue       = "foreign_identity_residue"
	mechanicCheckMisclassifiedFinancialEvents = "misclassified_financial_events"
	mechanicCheckGarbageKnowledgeFacts        = "garbage_knowledge_facts"
	mechanicCheckGoshScriptingEngine          = "gosh_scripting_engine"
	mechanicCheckSensitiveFilePermissions     = "sensitive_file_permissions"
	mechanicCheckConfigFile                   = "config_file"
	mechanicCheckDatabasePath                 = "database_path"
	mechanicCheckSkillsDirAlignment           = "skills_dir_alignment"
)
