package db

// retentionBucket records HOW a timestamped, potentially-growing table earns its place in
// state.db. The operator's retention principle (2026-06-29): nothing is kept forever; usefulness
// is the criterion, and the MECHANISM of proving usefulness varies by data type. The enumeration
// test (TestRetentionRegistry_EveryTimestampedTableClassified) fails on any created_at-bearing
// table missing from retentionClassification, so a new growth-prone table cannot silently bloat
// the hot DB the way working/episodic memory and pipeline_traces did before pruning.
type retentionBucket int

const (
	// retentionAgeBounded: telemetry/diagnostics/operational records useful only within an RCA or
	// operational window; pruned by age (some via existing rules in hygiene_recurring.go, others
	// pending a rule). The default for append-only event/trace/log rows.
	retentionAgeBounded retentionBucket = iota
	// retentionUsageDriven: memory that earns its place by recall/reinforcement, not a clock;
	// retained by the decay->stale->prune lifecycle. (Recall-reinforcement wiring is roadmapped;
	// today the basis is value/age + decontamination — this bucket records the INTENDED basis.)
	retentionUsageDriven
	// retentionUserDecided: the user sets the lifetime (a sensible default, overridable shorter OR
	// longer); the framework educates on the consequence of an override, never forbids. Audit,
	// security, financial, and authority/consent trails live here — a compliance call the operator
	// delegated to the user, not a framework keep-forever.
	retentionUserDecided
	// retentionStaticExempt: not append-only growth — bounded by domain cardinality (one row per
	// identity/role/device/skill/config) or a derived cache whose lifecycle follows its source, so
	// independent age-retention does not apply.
	retentionStaticExempt
)

// retentionClass pairs a bucket with a specific reason. The reason documents the keep/prune
// intent (Rule 16): why this table earns its place the way it does, so a classification is a
// recorded decision, not a silent omission.
type retentionClass struct {
	bucket retentionBucket
	reason string
}

// retentionCutoffColumn overrides the timestamp an age prune compares against, for tables that
// do not stamp created_at. Without it "prune by age" does not name its own column: hygiene_log
// stamps sweep_at, so it is invisible to the created_at-keyed enumeration test AND to any prune
// or reclamation probe that assumes created_at. A map keyed only by the exceptions keeps the
// classification entries themselves uncluttered.
var retentionCutoffColumn = map[string]string{
	"hygiene_log": "sweep_at",
	// setting_audit stamps set_at: the moment the value was set is the moment the audit fact begins.
	"setting_audit": "set_at",
	// A pad's forensic life starts when it is ARCHIVED, not when it was written: a long-running
	// task's pad would otherwise age out of the archive the moment it entered it.
	"scratchpad_archive": "archived_at",
	// A calendar reference is written when the event is BOOKED, which may be months before the
	// event happens. On created_at the reference for next quarter's meeting would be deleted
	// while the meeting is still ahead -- a live record, not an aged one. The question the policy
	// asks is how long after a meeting ends the pointer to it is kept, so ends_at is the column.
	"calendar_refs": "ends_at",
	// The memory curation logs stamp updated_at: the last attempt is when the row's RCA life begins.
	"fact_extraction_log":        "updated_at",
	"image_description_log":      "updated_at",
	"entity_typing_log":          "updated_at",
	"episode_summary_log":        "updated_at",
	"fact_durability_log":        "updated_at",
	"correction_log":             "updated_at",
	"source_extraction_log":      "updated_at",
	"inspiration_log":            "updated_at",
	"agency_rule_extraction_log": "updated_at",
	"agency_bounds":              "updated_at",
}

// cutoffColumnFor returns the timestamp column an age prune (and the reclamation probe) must use
// for table. created_at is the convention; the registry above records every departure from it.
func cutoffColumnFor(table string) string {
	if c, ok := retentionCutoffColumn[table]; ok {
		return c
	}
	return "created_at"
}

// retentionClassification classifies every table that carries a created_at timestamp. The
// enumeration test enforces completeness; this map is the single declarative source of the
// keep/prune intent. Detection is by created_at column, NOT by naming — session_messages, a
// worst-offender for bloat, does not match a *_events/_log naming heuristic.
var retentionClassification = map[string]retentionClass{
	// --- age-bounded telemetry / diagnostics / traces (RCA window) ---
	"turn_diagnostic_events": {retentionAgeBounded, "per-turn RCA diagnostics; pruned past the RCA-floor window (repairAgedTurnDiagnostics)"},
	tableTurnDiagnostics:       {retentionAgeBounded, "per-turn diagnostic rows; RCA-window telemetry, prune by age"},
	"turn_interruptions":     {retentionAgeBounded, "per-turn cancellation forensic record; RCA-window telemetry, pruned with its session (deleteSessionCascade)"},
	"model_selection_events": {retentionAgeBounded, "per-turn model-selection trace; pruned past the RCA-floor window (repairAgedModelSelectionEvents)"},
	tablePipelineTraces:        {retentionAgeBounded, "per-turn pipeline trace (~46MB at the bloat outage); pruned on session cascade + age"},
	"react_traces":           {retentionAgeBounded, "per-turn ReAct reasoning trace; RCA telemetry, prune by age"},
	"tool_calls":             {retentionAgeBounded, "per-turn tool-invocation log; RCA telemetry, prune by age"},
	// One row per outbound email, forever, unless pruned: this is append-only growth in proportion
	// to how much mail the agent sends. A claim only has to outlive the retry chain that could
	// resend the same message -- once no retry can still fire, the row is protecting nothing and is
	// pure bloat, so age is the right basis and the window can be short.
	"mail_messages": {retentionAgeBounded, "mail thread model keyed by Message-ID; a row is needed only to thread the next reply to that correspondent, and each reply carries its own References, so past the window a pruned row costs at most one new thread"},
	"mail_outbox":   {retentionAgeBounded, "outbound-mail dedup claims; a claim is useful only while a resend of that message is still possible, so it prunes by age well inside the operational window, EXCEPT outcome='unknown' rows (an ambiguous send awaiting a human), which are never age-pruned"},
	// One row per calendar event the assistant knows about, written on every create and update.
	// The row is a pointer to an event, useful while the event is current or recent enough to
	// explain an action taken over it (EA-R54). Once the meeting is long over, nothing reads it
	// and it is pure growth, so age past the event is the right basis (EA-R85).
	"calendar_refs":              {retentionAgeBounded, "calendar event references; useful while the event is current or recently past, pruned past the window on ends_at (repairAgedCalendarRefs)"},
	"actuation_ledger":           {retentionAgeBounded, "per-session terminal outcome of each consequential actuation; RCA telemetry + claim grounding, prune by age with its session"},
	"consolidation_log":          {retentionAgeBounded, "memory-consolidation run log; operational telemetry, prune by age"},
	"memory_repairs":             {retentionUserDecided, "audit trail of autonomous memory repairs with the bytes each one replaced; the operator decides how long undo stays possible"},
	"fact_supersession_log":      {retentionUserDecided, "audit trail of each durable fact a newer one superseded, with the exact request and reply; at most one row per durable fact, deleted with its session"},
	"hygiene_log":                {retentionAgeBounded, "DB-hygiene run log; operational telemetry, prune by age"},
	"heartbeat_task_results":     {retentionAgeBounded, "heartbeat task outcomes; loss-tolerant telemetry, prune by age"},
	"metric_snapshots":           {retentionAgeBounded, "periodic metric snapshots; time-series telemetry, prune by age"},
	"session_model_performance":  {retentionAgeBounded, "per-session model performance samples; telemetry, prune by age"},
	"shadow_routing_predictions": {retentionAgeBounded, "shadow model-routing predictions; ML evaluation telemetry, prune by age"},
	"agency_evaluations":         {retentionAgeBounded, "agency self-evaluation records; telemetry, prune by age"},
	"agent_delegation_outcomes":  {retentionAgeBounded, "delegation outcome records; per-delegation telemetry, prune by age"},
	"task_events":                {retentionAgeBounded, "task lifecycle event log; per-event telemetry, prune by age"},
	"task_steps":                 {retentionAgeBounded, "task step records; child of tasks, prune with the parent task window"},
	"os_personality_history":     {retentionAgeBounded, "personality-change history log; append-only audit-of-self, prune older entries by age"},
	"turn_feedback":              {retentionAgeBounded, "per-turn user feedback signal; prune by age once aggregated"},
	"revenue_feedback":           {retentionAgeBounded, "agency revenue-seeking feedback telemetry, prune by age"},
	"session_digests":            {retentionAgeBounded, "rolling session summary digests; prune stale digests by age"},
	"context_snapshots":          {retentionAgeBounded, "transient context snapshots; prune by age"},
	"context_checkpoints":        {retentionAgeBounded, "transient context checkpoints; prune by age"},
	"tasks":                      {retentionAgeBounded, "stale pending orchestration tasks pruned past staleDeadTaskRetentionDays (repairStaleDeadTasks)"},
	"agent_tasks":                {retentionAgeBounded, "completed/abandoned agent tasks; prune terminal rows by age"},
	"revenue_opportunities":      {retentionAgeBounded, "agency opportunity records; prune stale/closed opportunities by age"},
	"discovered_agents":          {retentionAgeBounded, "network-discovery records; prune stale discoveries by age (re-discoverable)"},
	"sessions":                   {retentionAgeBounded, "conversation sessions; expired sessions pruned past a window (cascade parent of messages/turns)"},
	tableSessionMessages:           {retentionAgeBounded, "conversation messages (the worst bloat offender); prune by age, preserving recall-index consistency"},
	"turns":                      {retentionAgeBounded, "conversation turns; prune with expired sessions by age"},
	tableExerciseResults:           {retentionAgeBounded, "model-exercise/benchmark rows; prune raw rows generously, confirming scorecard aggregates persist first"},
	"episode_mechanics":          {retentionAgeBounded, "how each turn ran (tools, outcome, model, time), for diagnostics, distillation and tool efficacy; recall does not read it; pruned by age with the telemetry tables"},

	// --- usage-driven memory (decay->stale->prune; earns its place by recall/reinforcement) ---
	tableEpisodicMemory:     {retentionUsageDriven, "earns its place by recall/reinforcement; demoted decay->stale then pruned (repairAgedStaleMemory)"},
	tableSemanticMemory:     {retentionUsageDriven, "earns its place by recall/reinforcement; demoted decay->stale then pruned (repairAgedStaleMemory)"},
	tableProceduralMemory:   {retentionUsageDriven, "procedural how-to memory; earns its place by reuse, decay the unused"},
	"relationship_memory": {retentionUsageDriven, "relationship memory; earns its place by recall, decay the unused"},
	"lesson_memory":       {retentionUsageDriven, "lessons from the principal's corrections (S1); one row per correction, deleted with its session; earns its place by recall at turn time, the next change of docs/design/dreaming-corrections.md"},
	"place_memory":        {retentionUsageDriven, "places named in extracted facts; a place goes when the last fact naming it goes (session delete)"},
	"entity_links":        {retentionUsageDriven, "links from places to contacts by fact; each goes with its fact"},
	"entity_aliases":      {retentionUsageDriven, "other names of an entity; each goes with the fact it was found in"},
	tableKnowledgeFacts:     {retentionUsageDriven, "learned facts; earn their place by recall (false-capability facts decontaminated separately)"},
	"hippocampus":         {retentionUsageDriven, "memory-formation structure; retained by the memory lifecycle, not a clock"},
	"memory_index":        {retentionUsageDriven, "recall index over memory; lifecycle follows the memory it indexes"},
	"learned_skills":      {retentionUsageDriven, "skills earn their place by reinforcement (learning.go reinforce success/failure), not age"},

	// --- user-decided audit / security / financial / authority (lifetime configurable; educate) ---
	// KOP-310: refused approval decisions.
	"approval_decision_refusals": {retentionUserDecided, "the trail of every refused approval decision (a replayed or spoofed button press, a non-operator answer, an email answer), with channel, actor and time; it is evidence only -- the decision of record is approval_requests -- so it shares the authority-audit window and pruning it never changes what may run"},

	"skill_cli_grant_events": {retentionUserDecided, "the trail of every operator grant, revocation and refusal of a skill cli_allowlist, with who decided and why; it is evidence only -- the live grant is skill_cli_grants -- so it shares the authority-audit window and pruning it never changes what a skill may run"},
	"rbac_audit_events":      {retentionUserDecided, "RBAC authority audit trail; lifetime is the user's call (compliance), educate on shortening below a forensics floor"},
	"abuse_events":           {retentionUserDecided, "abuse/security forensics; user-set lifetime, educate on the consequence"},
	"scratchpad_archive":     {retentionUserDecided, "expired task scratchpads kept as forensic documents: an archived pad from a failed multi-stage run IS the recorded state needed to root-cause it (Rule 14), so it is never unattended-deleted. Growth is bounded by newest-N reclaim under the mechanic's propose/confirm posture, and distillation routes the durable wisdom out first, leaving a husk the user may then reclaim"},
	"transactions":           {retentionUserDecided, "financial transaction records; user/compliance-set lifetime, educate on shortening below an accounting floor"},
	"x402_payments":          {retentionUserDecided, "x402 payment records; financial, user-set lifetime with education"},
	"service_requests":       {retentionUserDecided, "inbound service sales: the ONLY record that a customer paid (payment_tx_hash, paid_amount, payment_verified_at have no second writer), so it lives on the financial window with the rest of the books, not on the operational quarantine clock"},
	"service_request_events": {retentionUserDecided, "audit trail of every accepted and refused service request transition, with the exact payment proof offered; financial evidence, so it shares the service_requests window"},
	"inference_costs":        {retentionUserDecided, "per-inference spend records; financial accounting, user-set lifetime (default prunes, extendable for books)"},
	"policy_decisions":       {retentionUserDecided, "authority/policy decision records; accountability trail, user-set lifetime"},
	"consent_requests":       {retentionUserDecided, "consent records; authority/consent trail, user-set lifetime"},
	tableApprovalRequests:      {retentionUserDecided, "approval records; authority trail, user-set lifetime"},
	"agency_decisions":       {retentionUserDecided, "autonomous-action decisions (Rule 14 accountability); user-set lifetime with education"},
	"peer_interaction_receipts": {retentionUserDecided, "peer-agent interaction receipts binding admission, Agent Card fingerprint, capability, gate decision, message digest, and settlement reference (KOP-171); authority trail, user-set lifetime"},
	"setting_audit":          {retentionUserDecided, "who set which app-required setting, when, and through which surface (secret values withheld); authority trail, user-set lifetime"},
	"mechanic_audit":         {retentionUserDecided, "audit trail of every autonomous or confirmed mechanic repair action applied or failed (KOP-75); user-set lifetime"},

	// Retirement disables a subagent; this row is the only record of why it went dark.
	"subagent_retirements": {retentionUserDecided, "which subagent retirement disabled, the last use the decision saw, why, and who asked; accountability trail, user-set lifetime"},

	// KOP-311. A held candidate is the operator's decision on what enters permanent memory, so the
	// queue keeps the authority-audit window. A pending row pruned by age was never approved, so
	// pruning it writes nothing to memory. The episodic mark lives and dies with its row.
	"memory_review_queue":        {retentionUserDecided, "memory candidates made from outside-author text, held for the operator's approve or reject; the decided rows are the trail of what the operator let into permanent memory"},
	"episodic_untrusted_source":  {retentionStaticExempt, "the outside-author mark on an episodic row; lives and dies with its episodic row (delete trigger), no independent age policy"},
	"inspiration_ideas":          {retentionUserDecided, "proactive candidate ideas generated by Dreaming Phase 3 idle reflection, with cited evidence; user-decided acceptance/rejection trail"},
	"inspiration_log":            {retentionStaticExempt, "forensic curation log of Dreaming Phase 3 idle reflection runs; bulky request/response payloads cleared by clearAgedCurationPayloads"},
	"agency_grant_requests":      {retentionUserDecided, "the agent's requests to act alone in one action class and the principal's answers (Dreaming Phase 3 item 6); authority trail"},
	"agency_rule_proposals":      {retentionUserDecided, "conversational agency-rule proposals extracted from principal messages awaiting explicit confirmation (Dreaming Phase 3 item 5); authority trail"},
	"agency_rule_extraction_log": {retentionStaticExempt, "per-message watermark log of Dreaming Phase 3 item 5 conversational rule extraction; lean status rows with no bulky payloads"},
	"agency_outreach":            {retentionUserDecided, "unasked messages the agent sent the operator with its own proposals, and the ones it held back, with the reason (Dreaming Phase 3 item 3); audit trail"},
	"commitments":                {retentionStaticExempt, "live commitment ledger tracking operator and agent commitments; bounded by operator commitments, never pruned by age"},
	"agency_initiative_events":   {retentionUserDecided, "proactive initiative RCA event log recording trigger, scoring, and outcome; audit trail"},
	"agency_bounds":              {retentionStaticExempt, "operator-defined agency policy bounds from the Decision C scenario questionnaire; bounded by scenario cardinality, never pruned by age"},
	"seed_pack_loans":            {retentionStaticExempt, "audit trail of expert seed packs lent to and withdrawn from this instance (Scenario S3); bounded by operator actions, never pruned by age"},
	"seed_pack_entries":          {retentionStaticExempt, "row-level provenance mapping each lent seed pack entry to its target memory row so withdraw touches only pack-owned rows; bounded by operator actions"},

	// --- static / domain-bounded / derived (no independent age-retention) ---
	"working_memory":              {retentionStaticExempt, "agency executive state; lifecycle owned per entry_type, not by age or recall: executive-state rows by agency-churn repair, scratchpad rows by the mechanic scratchpad-drift domain (TierAutoApply, archives orphaned and stranded pads on the maintenance heartbeat). Session-orphan cleanup deliberately does NOT cascade here -- an orphaned row is kept for forensics -- so the drift domain is what bounds the scratchpad half"},
	"embeddings":                  {retentionStaticExempt, "derived embedding vectors; pruned with their source row, no independent age policy"},
	"memory_scope":                {retentionStaticExempt, "scope tags on memory rows; live and die with their memory row (per-table delete triggers plus the consolidation orphan sweep), no independent age policy"},
	"tool_embeddings":             {retentionStaticExempt, "derived tool embeddings; bounded by tool count, refreshed on tool change"},
	"skills":                      {retentionStaticExempt, "skill catalog; bounded by the defined skill set"},
	"skill_cli_grants":            {retentionStaticExempt, "the live operator grant of a skill cli_allowlist, one row per skill+binary, bounded by the skill set; read at the point a binary is authorized, so a clock prune would silently disarm a working skill. It ends when an operator revokes it, not when it gets old"},
	"model_policies":              {retentionStaticExempt, "model routing policies; configuration, bounded"},
	"rbac_users":                  {retentionStaticExempt, "RBAC users; bounded by user cardinality"},
	"rbac_role_assignments":       {retentionStaticExempt, "RBAC role assignments; bounded by users x roles"},
	"rbac_identity_bindings":      {retentionStaticExempt, "RBAC identity bindings; bounded by identities"},
	"rbac_admitted_chats":         {retentionStaticExempt, "in-chat /admit admissions; one row per admitted chat, bounded by chat cardinality, lifecycle owned by admit/revoke-chat not age"},
	"sub_agents":                  {retentionStaticExempt, "sub-agent registry; bounded by the configured sub-agent set"},
	"delivery_queue":              {retentionStaticExempt, "outbound delivery queue; drains operationally, bounded by pending volume"},
	"app_records":                 {retentionStaticExempt, "durable app decisions, risks and actions; deliberately NOT memory, so the decay and prune lifecycle never reaches them. Lifecycle is owned by the app that wrote the record, and the only content erasure is explicit redaction in place (EA-R85), which keeps the row"},
	"app_action_autonomy":         {retentionStaticExempt, "one row per app action holding its current mode; bounded by the number of app actions, which is domain cardinality"},
	"app_action_autonomy_history": {retentionUserDecided, "authority trail of every mode change with actor and reason, same class as rbac_audit_events; the operator decides how long it is kept"},
	"app_action_outcomes":         {retentionUserDecided, "the approved, rejected and overridden evidence an operator graduates an action on; superseded epochs stay for root-cause work, so the operator decides when to drop them"},
	"app_action_shadow_log":       {retentionUserDecided, "what an app would have done in shadow mode; a named auditor reads it before graduation (PM-R70), so the operator decides how long it is kept"},
	"outbound_write_queue":        {retentionStaticExempt, "outbound write queue, modelled on delivery_queue and classed the same: it holds live work, and a dead-lettered write is operator work (list, replay) that age must never expire. Succeeded rows are pruned on request, not by age policy: PruneSucceeded names the status in the statement, so no age can reach a dead letter"},
	"outbound_write_attempts":     {retentionUserDecided, "one row per attempt with its outcome and error: the only trail of why a write failed or dead-lettered, since the queue row keeps just the last error. It is the record of what an agent sent to an external system, so it sits on the audit window (hygiene_retention_age_rules.go) and the operator decides how long it is kept"},
	// --- tables that stamp updated_at and no created_at (the enumeration reads both) ---
	"treasury_state":          {retentionStaticExempt, "one row of current treasury balances, overwritten in place"},
	"runtime_settings":        {retentionStaticExempt, "one row per runtime setting key; bounded by the set of keys"},
	"wallet_balances":         {retentionStaticExempt, "one row per wallet asset, overwritten in place; bounded by held assets"},
	"rbac_role_tool_policies": {retentionStaticExempt, "one tool policy per RBAC role; bounded by roles"},
	"rbac_channel_usernames":  {retentionStaticExempt, "one row per channel username to sender binding; bounded by identities"},
	"memory_clusters":         {retentionStaticExempt, "derived cache of memory clusters, rebuilt from memory by clustering; its lifecycle follows its source"},
	// The memory curation logs. A row is the watermark that stops curation from sending a unit to
	// the model again, so it lives as long as its source and is deleted with its session. Its
	// request and reply payloads are cleared past the diagnostics window (clearAgedCurationPayloads).
	"fact_extraction_log":   {retentionStaticExempt, "one watermark row per principal message, deleted with its session; payloads cleared by age"},
	"image_description_log": {retentionStaticExempt, "one watermark row per image message, deleted with its session; payloads cleared by age"},
	"entity_typing_log":     {retentionStaticExempt, "one watermark row per typed fact, deleted with the fact's session; payloads cleared by age"},
	"episode_summary_log":   {retentionStaticExempt, "one watermark row per summarized episode, deleted with its session; payloads cleared by age"},
	"fact_durability_log":   {retentionStaticExempt, "one watermark row per durability decision, deleted with the fact's session; payloads cleared by age"},
	"correction_log":        {retentionStaticExempt, "one watermark row per principal message checked for a correction, deleted with its session; payloads cleared by age"},
	"source_extraction_log": {retentionStaticExempt, "one watermark row per tool-result chunk, deleted with its session; payloads (up to chunk_runes of outside text) cleared by age"},
}
