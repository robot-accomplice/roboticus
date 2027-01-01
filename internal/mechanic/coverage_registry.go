// coverage_registry.go — which subsystems the mechanic can actually see.
//
// The mechanic is THE surface for ensuring the framework functions properly: all-seeing, and as
// close to all-powerful over its repair as safety allows. That is a universal requirement, not a
// property of whichever subsystem last got attention, so it needs the same treatment the retention
// registry gives timestamped tables: an ENUMERATION over reality, with every entry classified and
// a test that fails on the ones nobody classified.
//
// The point is the failure mode this catches. A subsystem that errors loudly gets fixed. One that
// quietly drifts into a stuck state -- rows nothing will ever reap, a backlog nothing drains, a
// knob that is configured but inert, a classification promising a lifetime nothing enforces --
// degrades the framework for months while every dashboard reads green. Those are exactly the
// states the mechanic exists to find, so a gap in its coverage is a gap in the framework's ability
// to know its own health. Recording gaps HONESTLY is the whole value: an unrecorded gap is
// indistinguishable from coverage.

package mechanic

// coverageClass says how a subsystem's drift is watched.
type coverageClass int

const (
	// coverageDomain: a named mechanic domain detects this subsystem's drift and repairs it.
	coverageDomain coverageClass = iota
	// coverageOwnedElsewhere: the package holds no durable state of its own. It is a typed
	// accessor or projection over state that ANOTHER subsystem owns, so that owner's domain is
	// where the drift is watched. Classifying it separately would double-count, not double-cover.
	coverageOwnedElsewhere
	// coverageStateless: pure logic, wire encoding, or an outbound client. Nothing persists, so
	// there is no state to drift. This is the only class that is genuinely exempt by nature.
	coverageStateless
	// coverageGap: this subsystem CAN reach a stuck or drifted state and nothing watches it. A
	// recorded gap is work queued, not work done -- but an unrecorded gap looks exactly like
	// coverage, which is why naming them is the point of this registry.
	coverageGap
)

// coverageEntry pairs a class with the specific reason, so a classification is a recorded decision
// rather than a silent assumption. For a gap the reason names WHAT can drift, so the entry is a
// usable work item and not a shrug.
type coverageEntry struct {
	class  coverageClass
	domain string // the covering domain, for coverageDomain
	reason string
}

// subsystemCoverage classifies every package under internal/. The enumeration test fails on any
// package missing here, which is what stops a new subsystem shipping unwatched by omission.
var subsystemCoverage = map[string]coverageEntry{
	// ── covered by a named domain ────────────────────────────────────────────────────────────
	"db":            {coverageDomain, DomainDatabase, "hygiene, retention, integrity, schema registry reconciliation"},
	"core":          {coverageDomain, DomainConfig, "config repair: heals legacy/inert values and validates the effective config"},
	"security":      {coverageDomain, DomainSecurity, "posture findings against the effective config"},
	"securityaudit": {coverageDomain, DomainSecurity, "audit surface reported by the security domain"},
	"keystore":      {coverageDomain, DomainSecurity, "encrypted credential vault and host-key migration; security and capability domains verify keystore health and required secrets"},
	"plugin":        {coverageDomain, DomainPluginsSkills, "installed plugin registry health"},
	"pluginstate":   {coverageDomain, DomainPluginsSkills, "plugin registry rows"},
	"skillstate":    {coverageDomain, DomainPluginsSkills, "learned-skill rows against the learning thresholds"},
	"packupdate":    {coverageDomain, DomainDisk, "superseded release artifacts are reclaimed by the disk domain"},
	"pkgfetch":      {coverageDomain, DomainDisk, "fetched package artifacts are reclaimed by the disk domain"},
	"update":        {coverageDomain, DomainDisk, "update/backup detritus is reclaimed by the disk domain"},
	"hardware":      {coverageDomain, DomainModelFit, "hardware facts drive the model-fit verdict"},
	"hostresources": {coverageDomain, DomainModelFit, "host resource facts drive the model-fit verdict"},
	"modelbench":    {coverageDomain, DomainModelFit, "benchmark results drive the model-fit verdict"},
	"modelstate":    {coverageDomain, DomainModelFit, "model catalog rows drive the model-fit verdict"},
	"llm":           {coverageDomain, DomainAutonomic, "recorded route diagnoses drive autonomic self-healing; model-fit covers selection"},

	// ── state watched through the store its rows live in ─────────────────────────────────────
	// These are typed accessors over state.db. Their drift IS row drift, which the database
	// domain's hygiene and retention passes own; a second classification would double-count.
	"agencystate":    {coverageOwnedElsewhere, "", "typed accessor over agency rows in state.db (database domain)"},
	"agentstate":     {coverageOwnedElsewhere, "", "typed accessor over agent rows in state.db (database domain)"},
	"appstate":       {coverageOwnedElsewhere, "", "typed accessor over app rows in state.db (database domain)"},
	"approvalstate":  {coverageOwnedElsewhere, "", "typed accessor over approval rows; retention covers the audit window"},
	"catalogstate":   {coverageOwnedElsewhere, "", "typed accessor over catalog rows in state.db (database domain)"},
	"channelstate":   {coverageOwnedElsewhere, "", "typed accessor over channel rows in state.db (database domain)"},
	"outboundstate":  {coverageOwnedElsewhere, "", "typed accessor over the outbound write queue rows in state.db (database domain); retention is the queue repo's status-guarded prune"},
	"configstate":    {coverageOwnedElsewhere, "", "enum registry derived from the config; config domain owns config drift"},
	"cronstate":      {coverageOwnedElsewhere, "", "typed accessor over schedule rows in state.db (database domain)"},
	"mcpstate":       {coverageOwnedElsewhere, "", "typed accessor over MCP rows in state.db (database domain)"},
	"memorystate":    {coverageOwnedElsewhere, "", "typed accessor over memory rows; database + scratchpad domains own the drift"},
	"sessionstate":   {coverageOwnedElsewhere, "", "typed accessor over session rows; the session reaper and retention own the lifecycle"},
	"themestate":     {coverageOwnedElsewhere, "", "typed accessor over theme rows in state.db (database domain)"},
	"tracestate":     {coverageOwnedElsewhere, "", "typed accessor over trace rows; retention bounds their growth"},
	"turnstate":      {coverageOwnedElsewhere, "", "typed accessor over turn rows; retention bounds their growth"},
	"walletstate":    {coverageOwnedElsewhere, "", "typed accessor over wallet rows; retention treats them as user-decided"},
	"workspacestate": {coverageOwnedElsewhere, "", "typed accessor over workspace rows; the workspace domain owns file drift"},

	// ── stateless: nothing persists, so nothing can drift ────────────────────────────────────
	"archfitness":      {coverageStateless, "", "test-only package: architecture fitness gates over the source tree; no runtime code, no state"},
	"evalpack":         {coverageStateless, "", "embedded offline behavioural evaluation packs executed in-memory against mock providers; holds no persistent state"},
	"bundledsidecar":   {coverageStateless, "", "a static registry of source facts about the bundled sidecars, enforced by a contract test; the sidecars themselves are covered under the packages that run them (llm, daemon, voice)"},
	"vecmath":          {coverageStateless, "", "pure vector arithmetic; no state, no I/O, no dependencies but math"},
	"textutil":         {coverageStateless, "", "pure string operations; no state, no I/O, no dependencies but unicode/utf8"},
	"breakerview":      {coverageStateless, "", "read-only projection for display"},
	"comparisonview":   {coverageStateless, "", "read-only projection for display"},
	"localruntimeview": {coverageStateless, "", "read-only projection for display"},
	"providerview":     {coverageStateless, "", "read-only projection for display"},
	"routingview":      {coverageStateless, "", "read-only projection for display"},
	"statsview":        {coverageStateless, "", "read-only projection for display"},
	"statusview":       {coverageStateless, "", "read-only projection for display"},
	"slackapi":         {coverageStateless, "", "Slack Web API client: one form-encoded call per method with a keystore token; it stores nothing, and the messages stay in the Slack workspace"},
	"httpx":            {coverageStateless, "", "outbound HTTP port; no persistent state"},
	"pathargs":         {coverageStateless, "", "pure functions over tool-call arguments (which names carry a path, which values look like one); no state, no I/O"},
	"netguard":         {coverageStateless, "", "pure SSRF/egress predicate; no persistent state"},
	"redact":           {coverageStateless, "", "pure redaction transform; no persistent state"},
	"parity":           {coverageStateless, "", "pure comparison helpers; no persistent state"},
	"version":          {coverageStateless, "", "build-stamped constants; no persistent state"},
	"proc":             {coverageStateless, "", "process-execution port; no persistent state of its own"},
	"compaction":       {coverageStateless, "", "pure context-compaction transform; no persistent state"},
	"calendar":         {coverageStateless, "", "outbound CalDAV client (KOP-358) over the iCalendar types in ical; it opens a connection per request and holds no store and no file"},
	"calendarruntime":  {coverageStateless, "", "reads [channels.calendar] and the keystore once at boot and builds the CalDAV client and free time settings; it stores nothing, and the events stay on the principal's CalDAV server, which the engine does not own"},
	"ical":             {coverageStateless, "", "pure iCalendar (RFC 5545) parse and serialize, split from calendar so that mail (and db through it) does not import net/http; no store, no connection, no file"},
	"freebusy":         {coverageStateless, "", "pure free time search over intervals the caller supplies; it holds no calendar and persists nothing"},
	"calsim":           {coverageStateless, "", "a local test CalDAV simulator: events live in memory for the lifetime of the process and the fixture is read-only input, so there is nothing durable to drift"},
	"mailsim":          {coverageStateless, "", "a local test mail simulator: mailboxes live in memory for the lifetime of the process and the failure script is read-only input, so there is nothing durable to drift"},
	"turnanalysis":     {coverageStateless, "", "pure per-turn analysis; its output is persisted by callers"},
	"modelsampler":     {coverageStateless, "", "pure sampling-parameter derivation"},
	"hfcatalog":        {coverageStateless, "", "outbound catalog client; cached artifacts are disk-domain territory"},
	"catalog":          {coverageStateless, "", "in-memory catalog assembly over modelstate rows"},
	"operator":         {coverageStateless, "", "pure operator-candidate derivation over session rows"},
	"daemoncontrol":    {coverageStateless, "", "control-plane RPC surface; no persistent state"},
	"agencyexec":       {coverageStateless, "", "execution helpers; agency rows are the persisted part"},
	"mediadevices":     {coverageStateless, "", "device enumeration; nothing persisted"},
	"audiocapture":     {coverageStateless, "", "streaming PCM capture behind a provider interface; nothing persisted, mirrors mediadevices"},
	"productknowledge": {coverageStateless, "", "embedded/fetched read-only pack; staleness is a build gate, not runtime drift"},
	"mechanic":         {coverageStateless, "", "the maintenance plane itself; its quarantine artifacts are disk-domain territory"},
	"osutil":           {coverageStateless, "", "path-identity helpers over the filesystem; reads but never persists, so nothing can drift"},
	"archive":          {coverageStateless, "", "pure tar/zip extraction with a caller-supplied mode policy; it owns nothing it writes, and the artifacts it unpacks are reclaimed by the disk domain under update, packupdate and pkgfetch"},
	"ledgervocab":      {coverageStateless, "", "a standard-library-only leaf holding the tool_calls.status and exercise result_class vocabulary plus pure predicates over it; the rows that carry those values are reaped by the database domain"},
	"errbus":           {coverageStateless, "", "an in-memory fan-out bus: subscribers receive errors while the process runs and nothing is written down, so no stored state can drift"},
	"events":           {coverageStateless, "", "an in-memory config-lifecycle event bus with no persistence, matching errbus"},
	"testutil":         {coverageStateless, "", "test-only fixture and temp-store helpers; never imported by production code"},
	"ratelimit":        {coverageStateless, "", "an in-memory token bucket rebuilt at every start; it holds no durable counter, so there is nothing that can drift between runs"},

	// ── KNOWN GAPS: these can drift and nothing watches them ─────────────────────────────────
	// Each names WHAT can drift, so the entry is a work item rather than a shrug. The ratchet
	// test forbids this set from growing.
	"agent":          {coverageDomain, DomainWiring, "approval gates naming tools that match no registered tool: an inert gate reads as protection while gating nothing"},
	"pipeline":       {coverageDomain, DomainLoops, "registered guards with no recorded violation in turn_diagnostic_events: an inventory of guards that never fire, which is either dead code or the shortlist for removal (recorded state cannot tell those apart, and the finding says so)"},
	"session":        {coverageDomain, DomainLoops, "an ACTIVE session with no new message for a month: hygiene reaps only dormant EXPIRED sessions, so one that never leaves 'active' is never reaped and never reported"},
	"schedule":       {coverageDomain, DomainLoops, "cron_jobs rows that cannot do their job: a delivery channel no longer configured, an enabled job long past its next run, or one failing every time"},
	"channel":        {coverageDomain, DomainCapability, "live /admit grants on a channel that is no longer configured or enabled: an access grant outliving its channel silently restores access when that channel is re-enabled"},
	"browser":        {coverageDomain, DomainDisk, "orphaned managed browser profiles are reclaimed by the disk domain; its actuation_ledger rows are reaped by the db domain's age-bounded prune"},
	"browserruntime": {coverageDomain, DomainCapability, "a browser process outliving the daemon that launched it, found by the PID its own launch record captured at spawn; its profile is reclaimed by the disk domain, which refuses any profile whose recorded process is still alive"},
	"wallet":         {coverageDomain, DomainCapability, "a wallet file whose passphrase is missing from the keystore (capability), and a balance poller whose wallet_balances writes have gone stale (loops)"},
	"mail":           {coverageDomain, DomainCapability, "a configured mailbox whose password or OAuth2 token is absent from the keystore, which otherwise fails only at send time"},
	"mailruntime":    {coverageOwnedElsewhere, "", "an 86-line config mapper with no SQL, no connection and no file of its own: the mail state it maps lives in the mail tables the db domain reaps and the credentials the capability domain checks"},
	"mcp":            {coverageDomain, DomainCapability, "an enabled MCP server whose namespaced tools have never been called across a mature instance: the tool surface silently shrank"},
	"oauth":          {coverageDomain, DomainCapability, "expired, missing or unparseable OAuth grants for enabled MCP servers, read from the keystore before the tool is next called"},
	"api":            {coverageDomain, DomainCapability, "bind posture: a non-loopback bind exposes the agent's full control surface, reported as a decision to confirm rather than a defect. Route REACHABILITY remains unwatched -- it needs the live server, and standard 3 says skip rather than guess"},
	"daemon":         {coverageDomain, DomainWiring, "configured-but-inert subsystem detection: a feature enabled in config whose durable evidence table stays empty across a mature instance"},
	"agency":         {coverageDomain, DomainLoops, "agency_evaluations rows showing a loop that runs and proposes nothing, or fails every time -- the case the wiring domain's ever/never check passes forever"},
	"camera":         {coverageDomain, DomainDisk, "capture scratch dirs stranded by a crashed capture are reclaimed by the disk domain"},
	"video":          {coverageDomain, DomainDisk, "frame-extraction scratch dirs stranded by a crashed capture are reclaimed by the disk domain"},
	"voice":          {coverageDomain, DomainCapability, "a configured LOCAL speech backend whose executable or model is not on the box, judged by the runtime's own resolvers; its capture scratch dirs are reclaimed by the disk domain"},
	"mediaegress":    {coverageOwnedElsewhere, "", "orchestration over voice/camera: it creates no artifact of its own, so the producing subsystem is where the drift is watched"},
	"mediaingress":   {coverageOwnedElsewhere, "", "orchestration over voice/camera: it creates no artifact of its own, so the producing subsystem is where the drift is watched"},
	"omni":           {coverageOwnedElsewhere, "", "optional full-duplex omni sidecar client and process supervisor orchestrated by daemon_omni; creates no durable DB state of its own"},
	"listen":         {coverageOwnedElsewhere, "", "the always-on listen loop orchestrates audiocapture, voice, mediaingress and the pipeline: its VAD and wake matcher are pure and it creates no artifact of its own, so each producing subsystem is where the drift is watched"},
	"selfknowledge":  {coverageStateless, "", "pure grading logic over the config field manifest: enumeration, sampling, tallying and refusal detection with no store, no file and no connection of its own"},
	"teaming":        {coverageDomain, DomainWiring, "multi-instance A2A peer teaming: configured a2a.peers checked against peer_interaction_receipts for configured-but-inert pairings"},
	"tui":            {coverageStateless, "", "VERIFIED 2026-07-23: 625 lines across app/ui/markdown, zero roboticus imports, no SQL, no filesystem write, no network -- a terminal renderer over state other subsystems own"},
}

// CoverageGaps returns the subsystems that can drift with nothing watching them, so the gap set is
// reportable rather than buried in a source file.
func CoverageGaps() map[string]string {
	out := make(map[string]string)
	for name, e := range subsystemCoverage {
		if e.class == coverageGap {
			out[name] = e.reason
		}
	}
	return out
}
