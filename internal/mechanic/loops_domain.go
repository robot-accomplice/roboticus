// loops_domain.go — Mechanic LOOPS domain: recurring work that still runs but has stopped
// producing.
//
// This is the NEXT question after the wiring domain's, and deliberately a separate one. Wiring asks
// "is this feature on and has it EVER run?" -- a binary, answered once, from the presence of any
// row at all. A loop that ran for months and quietly stopped passes that check forever: the
// evidence table is not empty, so nothing is reported, and the operator finds out when they notice
// a stale number or a schedule that never fired.
//
// The failures here look identical from outside: everything is enabled, the process is up, no error
// is logged, and the work simply is not happening.
//
//	schedule -- a job whose delivery channel is gone fires into nothing; an enabled job long past
//	            its next run is one nothing is executing; a job failing every time is not a job
//	agency   -- the loop evaluates and proposes nothing, every time
//	session  -- an active session nothing has touched in weeks, which the expiry sweep never sees
//	            because it reaps only DORMANT EXPIRED sessions
//	wallet   -- the balance poller's own writes are its heartbeat, and nobody was reading it
//
// Every check is a query over state the system already writes down. Nothing here makes a network
// call, spawns a process, or writes anything: this domain diagnoses and proposes, and the repairs
// its findings point at belong to the operator.

package mechanic

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// DomainLoops is the stable domain name.
const DomainLoops = "loops"

const (
	// loopsMaturityTurns matches the wiring and capability domains deliberately: three detectors
	// disagreeing about what "mature" means would report the same instance three different ways.
	loopsMaturityTurns = wiringMaturityTurns
	// cronOverdueGrace is how far past its next_run_at an ENABLED job may sit before nothing is
	// running it. Generous, because a busy or briefly-stopped daemon catches up; a job an hour
	// overdue is not a slow scheduler, it is one that is not scheduling.
	cronOverdueGrace = time.Hour
	// cronConsecutiveErrorLimit is when a repeatedly failing job stops being a transient and
	// becomes a job that does not work. It fires forever and accomplishes nothing every time.
	cronConsecutiveErrorLimit = 5
	// staleActiveSessionAge is how long an ACTIVE session may go with no new message before it is
	// stuck rather than idle. Weeks, not days: a conversation resumed after a fortnight is normal
	// use, and reporting it would be reporting the operator's own working rhythm.
	staleActiveSessionAge = 30 * 24 * time.Hour
	// agencyEvaluationWindow is how many recent evaluations must ALL come back empty (or failed)
	// before the loop is judged to have stopped producing. One empty evaluation means there was
	// nothing to do; a run of them means it has stopped finding anything at all.
	agencyEvaluationWindow = 20
)

// loopsDomain reports recurring work that runs without producing.
type loopsDomain struct {
	store *db.Store
	cfg   *core.Config
	// guardNames is the REGISTERED guard set, supplied by a caller that has one. Empty disables the
	// silent-guard inventory rather than guessing at the set.
	//
	// Registered, not per-turn active: a preset can materialize a subset, so a name here may
	// legitimately never fire because it was never in the chain for this instance's preset. The
	// finding says "registered" for exactly that reason -- overstating it as "active" would turn a
	// correct configuration into a reported anomaly.
	guardNames []string
}

func (d loopsDomain) Name() string   { return DomainLoops }
func (d loopsDomain) Tier() RiskTier { return TierProposeOnly }

// LoopsAnalysis is the typed Detail: the state picture behind the findings. Each Checked field
// distinguishes "looked and found nothing wrong" from "could not look", which are different
// reports and must never read the same.
type LoopsAnalysis struct {
	InstanceTurns        int      `json:"instance_turns"`
	Mature               bool     `json:"mature"`
	CronJobsChecked      int      `json:"cron_jobs_checked"`
	OrphanedDeliveries   int      `json:"orphaned_deliveries,omitempty"`
	OverdueJobs          int      `json:"overdue_jobs,omitempty"`
	FailingJobs          int      `json:"failing_jobs,omitempty"`
	AgencyEvalsChecked   int      `json:"agency_evaluations_checked"`
	StaleActiveSessions  int      `json:"stale_active_sessions,omitempty"`
	BalanceAgeSeconds    int      `json:"balance_age_seconds,omitempty"`
	BalancePollerChecked bool     `json:"balance_poller_checked"`
	GuardsChecked        int      `json:"guards_checked"`
	SilentGuards         []string `json:"silent_guards,omitempty"`
}

// Repair runs every loop check. apply is ignored: this domain proposes only and mutates nothing,
// so there is no apply path to gate. It is analysis, and the runner's tier choke point keeps it
// that way.
func (d loopsDomain) Repair(ctx context.Context, apply bool) (DomainReport, error) {
	return d.run(ctx, apply, nil)
}

// RepairSelected applies only the findings the operator accepted (selectiveRepairer).
//
// The loops domain was entirely report-only: every finding it raised carried a Remediation telling
// the operator to go and do it themselves. That is right for a diagnosis the mechanic genuinely
// cannot act on (a job whose channel was deleted needs a human to say which channel), and wrong for
// one it can: archiving a session that has been "active" with no message for weeks is bounded,
// reversible, and needs no decision. The charter is conclude -> recommend -> ACT, and a finding that
// can only ever recommend is a dead end wearing a diagnosis.
func (d loopsDomain) RepairSelected(ctx context.Context, sel Selection) (DomainReport, error) {
	return d.run(ctx, true, sel)
}

func (d loopsDomain) run(ctx context.Context, apply bool, sel Selection) (DomainReport, error) {
	report := DomainReport{Domain: d.Name(), Tier: d.Tier()}
	if d.store == nil || d.cfg == nil {
		return report, nil
	}
	analysis := LoopsAnalysis{}
	turns, err := recordedTurnCount(ctx, d.store)
	if err != nil {
		report.Err = fmt.Errorf("loops domain: instance maturity probe failed: %w", err)
		return report, report.Err
	}
	analysis.InstanceTurns = turns
	analysis.Mature = analysis.InstanceTurns >= loopsMaturityTurns

	d.checkCronJobs(ctx, &report, &analysis)
	d.checkAgencyProductivity(ctx, &report, &analysis)
	d.checkStuckActiveSessions(ctx, &report, &analysis, apply, sel)
	d.checkBalancePollerFreshness(ctx, &report, &analysis)
	d.checkSilentGuards(ctx, &report, &analysis)

	report.Detail = analysis
	return report, nil
}

// checkCronJobs reports schedules that cannot do what they were set up to do.
func (d loopsDomain) checkCronJobs(ctx context.Context, report *DomainReport, a *LoopsAnalysis) {
	rows, err := d.store.QueryContext(ctx,
		`SELECT id, name, delivery_mode, COALESCE(delivery_channel, ''), next_run_at,
		        consecutive_errors, COALESCE(last_error, '')
		 FROM cron_jobs WHERE enabled = 1`)
	if err != nil {
		return // no cron table on this instance: nothing recorded is not evidence of failure
	}
	defer func() { _ = rows.Close() }()

	configured := configuredChannelNames(d.cfg)
	now := time.Now().UTC()
	for rows.Next() {
		var id, name, mode, channel, lastErr string
		var nextRun *int64
		var consecutiveErrors int
		if err := rows.Scan(&id, &name, &mode, &channel, &nextRun, &consecutiveErrors, &lastErr); err != nil {
			continue
		}
		a.CronJobsChecked++

		// A job that delivers to a channel the operator has since turned off runs on schedule,
		// succeeds, and its output reaches nobody. Nothing anywhere reports that today.
		if ch := strings.ToLower(strings.TrimSpace(channel)); ch != "" && mode != "none" && !configured[ch] {
			a.OrphanedDeliveries++
			report.Proposed = append(report.Proposed, Action{
				Summary: fmt.Sprintf("scheduled job %q delivers to channel %q, which is not configured: it runs and its output reaches nobody", name, ch),
				Remediation: fmt.Sprintf("re-enable the %s channel, point the job at a configured one, or disable the job. "+
					"It is currently doing its work and discarding the result.", ch),
			})
		}

		if consecutiveErrors >= cronConsecutiveErrorLimit {
			a.FailingJobs++
			detail := "no error recorded"
			if strings.TrimSpace(lastErr) != "" {
				detail = strings.TrimSpace(lastErr)
			}
			report.Proposed = append(report.Proposed, Action{
				Summary: fmt.Sprintf("scheduled job %q has failed %d times in a row: %s", name, consecutiveErrors, detail),
				Remediation: "fix the cause or disable the job. It keeps firing on schedule and accomplishing nothing, " +
					"so the schedule looks healthy from every angle except its results.",
			})
		}

		// An ENABLED job whose next run is long past is one nothing is executing -- a dead
		// scheduler loop, or a lease no live holder will ever release.
		if nextRun != nil {
			if overdue := now.Sub(db.TimeFromEpochMs(*nextRun)); overdue > cronOverdueGrace {
				a.OverdueJobs++
				report.Proposed = append(report.Proposed, Action{
					Summary: fmt.Sprintf("scheduled job %q was due %s ago and has not run: nothing is executing it", name, overdue.Round(time.Minute)),
					Remediation: "check that the daemon's scheduler loop is running and that no stale lease is held for this job. " +
						"An enabled schedule that never fires is indistinguishable from a working one until someone looks for its output.",
				})
			}
		}
	}
}

// checkAgencyProductivity reports an agency loop that evaluates and proposes nothing.
//
// The wiring domain already covers "agency is on and has NEVER recorded a decision". This is the
// case that check passes forever: the loop is running, rows are being written, and every one of
// them is empty. Its providers have stopped finding work, and the only evidence is in its own
// audit rows, which is exactly what the coverage gap said.
func (d loopsDomain) checkAgencyProductivity(ctx context.Context, report *DomainReport, a *LoopsAnalysis) {
	if !d.cfg.Agency.Enabled || !a.Mature {
		return
	}
	rows, err := d.store.QueryContext(ctx,
		`SELECT candidate_count, outcome, COALESCE(error, '') FROM agency_evaluations
		 ORDER BY created_at DESC LIMIT ?`, agencyEvaluationWindow)
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()

	var withCandidates, failed int
	for rows.Next() {
		var candidates int
		var outcome, errText string
		if err := rows.Scan(&candidates, &outcome, &errText); err != nil {
			continue
		}
		a.AgencyEvalsChecked++
		if candidates > 0 {
			withCandidates++
		}
		if outcome != "ok" || strings.TrimSpace(errText) != "" {
			failed++
		}
	}
	if a.AgencyEvalsChecked < agencyEvaluationWindow {
		// Not enough history for a RUN of empty evaluations to mean anything.
		return
	}
	if failed == a.AgencyEvalsChecked {
		report.Proposed = append(report.Proposed, Action{
			Summary: fmt.Sprintf("every one of the last %d agency evaluations failed: the loop runs and never completes", a.AgencyEvalsChecked),
			Remediation: "read the error on the most recent row of agency_evaluations. Proactive work discovery is enabled " +
				"and producing nothing, which looks identical to having nothing to propose.",
		})
		return
	}
	if withCandidates == 0 {
		report.Proposed = append(report.Proposed, Action{
			Summary: fmt.Sprintf("the last %d agency evaluations all found zero candidates: the loop runs and proposes nothing", a.AgencyEvalsChecked),
			Remediation: "check that the agency providers still have data to work from (memory, tasks, relationships, schedule). " +
				"A loop that proposes nothing is indistinguishable from a quiet week unless someone counts.",
		})
	}
}

// checkStuckActiveSessions reports an ACTIVE session nothing has touched in a long time.
//
// It deliberately measures the newest MESSAGE, not sessions.updated_at: that column is bumped when
// a session is archived, not when it is used, so reading it as an activity proxy would call a busy
// session stale and a stale one fresh. Hygiene's session retention reaps DORMANT EXPIRED sessions,
// so one that never leaves 'active' is never reaped and never reported -- it just accumulates.
func (d loopsDomain) checkStuckActiveSessions(ctx context.Context, report *DomainReport, a *LoopsAnalysis, apply bool, sel Selection) {
	if !a.Mature {
		return
	}
	// Epoch ms, not text: session_messages.created_at and sessions.created_at are INTEGER
	// (KOP-434). SQLite sorts every INTEGER before every TEXT, so an INTEGER column is always
	// "less than" a text cutoff -- this check would count, and the apply pass would archive,
	// EVERY active session.
	cutoff := db.EpochMs(time.Now().UTC().Add(-staleActiveSessionAge))
	var count int
	err := d.store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sessions s
		 WHERE s.status = 'active'
		   AND COALESCE((SELECT MAX(m.created_at) FROM session_messages m WHERE m.session_id = s.id), s.created_at) < ?`,
		cutoff).Scan(&count)
	if err != nil || count == 0 {
		return
	}
	a.StaleActiveSessions = count
	const key = "loops:stale-active-sessions"
	action := Action{
		Key: key,
		Summary: fmt.Sprintf("archive %d session(s) that have been 'active' with no new message for over %d days: they are stuck, not idle",
			count, int(staleActiveSessionAge.Hours()/24)),
		Reversal: "the sessions are set to 'archived', not deleted; their messages and turns are untouched and the " +
			"status can be set back to 'active' directly",
	}
	if !apply || !sel.Accepts(key) {
		report.Proposed = append(report.Proposed, action)
		return
	}
	ids, err := d.staleActiveSessionIDs(ctx, cutoff)
	if err != nil {
		action.Error = err.Error()
		report.Failed = append(report.Failed, action)
		return
	}
	archived := 0
	for _, id := range ids {
		if aerr := d.store.ArchiveSession(ctx, id); aerr != nil {
			// Per-item resilience: one session that will not archive records its own cause
			// rather than abandoning the rest of the batch.
			report.Failed = append(report.Failed, Action{
				Summary: fmt.Sprintf("archive stuck session %s", id),
				Error:   aerr.Error(),
			})
			continue
		}
		archived++
	}
	if archived > 0 {
		action.Summary = fmt.Sprintf("archived %d stuck 'active' session(s) with no message for over %d days",
			archived, int(staleActiveSessionAge.Hours()/24))
		report.Applied = append(report.Applied, action)
	}
}

// staleActiveSessionIDs lists the sessions the stuck-session check counted, using the SAME cutoff
// so the apply pass acts on exactly what the propose pass reported rather than re-deriving a window
// that may have moved between the two.
func (d loopsDomain) staleActiveSessionIDs(ctx context.Context, cutoff int64) ([]string, error) {
	rows, err := d.store.QueryContext(ctx,
		`SELECT s.id FROM sessions s
		 WHERE s.status = 'active'
		   AND COALESCE((SELECT MAX(m.created_at) FROM session_messages m WHERE m.session_id = s.id), s.created_at) < ?`,
		cutoff)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if serr := rows.Scan(&id); serr != nil {
			return nil, serr
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// checkBalancePollerFreshness reports a balance poller that has stopped producing.
//
// The poller writes wallet_balances on every successful cycle, so the newest updated_at is a
// heartbeat nobody was reading. A stale one means the loop died, the RPC endpoint stopped
// answering, or the wallet cannot be opened -- from the operator's side those are one symptom (the
// balance displayed is a number from some hours ago, presented exactly like a current one).
//
// It lives HERE rather than with the wallet's other checks because the question is loop liveness,
// not whether a configured capability could work at all. The capability domain answers the second;
// this answers the first, and they fail differently.
func (d loopsDomain) checkBalancePollerFreshness(ctx context.Context, report *DomainReport, a *LoopsAnalysis) {
	interval := d.cfg.Wallet.BalancePollSeconds
	if interval <= 0 || strings.TrimSpace(d.cfg.Wallet.RPCURL) == "" {
		return // the poller is deliberately off; stale balances are the configured outcome
	}
	stale := time.Duration(interval) * time.Second * walletBalanceStaleIntervals
	if stale < walletBalanceStaleFloor {
		stale = walletBalanceStaleFloor
	}

	var newest *string
	if err := d.store.QueryRowContext(ctx, `SELECT MAX(updated_at) FROM wallet_balances`).Scan(&newest); err != nil {
		return // no table yet: nothing recorded is not evidence of failure
	}
	a.BalancePollerChecked = true
	if newest == nil || strings.TrimSpace(*newest) == "" {
		if a.Mature {
			report.Proposed = append(report.Proposed, Action{
				Summary: "the wallet balance poller is configured but has never recorded a balance: no row in wallet_balances",
				Remediation: fmt.Sprintf("check that %q answers and that the wallet passphrase is in the keystore. "+
					"Every balance the product displays comes from this table, so an empty one means every figure shown "+
					"is a default rather than a measurement.", d.cfg.Wallet.RPCURL),
			})
		}
		return
	}
	ts, err := parseSQLiteTimestamp(*newest)
	if err != nil {
		return // an unparseable stamp is an instrumentation question, not evidence of a dead poller
	}
	age := time.Since(ts)
	a.BalanceAgeSeconds = int(age.Seconds())
	if age <= stale {
		return
	}
	report.Proposed = append(report.Proposed, Action{
		Summary: fmt.Sprintf("wallet balances have not updated in %s (poll interval %ds): the balance poller or its RPC endpoint has stopped producing",
			age.Round(time.Minute), interval),
		Remediation: fmt.Sprintf("check that %q is still answering and that the daemon's wallet poller is running. "+
			"Every balance the product displays comes from this table, so while it is stale the figures are simply old -- "+
			"they do not announce themselves as such.", d.cfg.Wallet.RPCURL),
	})
}

// checkSilentGuards reports registered guards that have never once fired.
//
// WHAT THIS CAN AND CANNOT SAY, because the difference matters. A guard that has never fired is
// EITHER unreachable -- its condition cannot be satisfied by any path that reaches it, which has
// happened here more than once -- OR working exactly as intended, because the shaping upstream of
// it means the situation it guards against never arises. Recorded state cannot tell those apart,
// and this deliberately does not pretend otherwise: it reports an inventory, not a defect.
//
// It is worth surfacing anyway because of the standing position on guards: a guard that fires is
// evidence that shaping already failed, so the framework's preference is to remove guards rather
// than accumulate them. A list of guards that have never fired across thousands of turns is the
// shortlist for that conversation, and today there is no way to obtain it at all.
//
// One finding for the whole set, never one per guard: a per-guard finding would bury a real
// problem under a wall of advisory noise.
func (d loopsDomain) checkSilentGuards(ctx context.Context, report *DomainReport, a *LoopsAnalysis) {
	if len(d.guardNames) == 0 || !a.Mature {
		return
	}
	fired, err := firedGuardNames(ctx, d.store)
	if err != nil {
		return // no recorded violations to read: absence of evidence, not evidence of absence
	}
	a.GuardsChecked = len(d.guardNames)

	var silent []string
	for _, name := range d.guardNames {
		if !fired[strings.ToLower(strings.TrimSpace(name))] {
			silent = append(silent, name)
		}
	}
	sort.Strings(silent)
	a.SilentGuards = silent
	if len(silent) == 0 {
		return
	}
	report.Proposed = append(report.Proposed, Action{
		Summary: fmt.Sprintf("%d of %d registered guards have never fired in %d recorded turns: %s",
			len(silent), len(d.guardNames), a.InstanceTurns, strings.Join(silent, ", ")),
		Remediation: "this is an inventory, not a defect: a guard that never fires is either unreachable or " +
			"correctly quiet because the shaping upstream of it works, and recorded state cannot tell those " +
			"apart. It is the shortlist worth reading, because a guard that fires means shaping already failed " +
			"-- so a guard that never fires is either dead code or a candidate for removal.",
	})
}

// firedGuardNames returns the lowercased names of every guard recorded as having flagged a
// response. Violations are stored as "<guard name>: <reason>" inside the details_json of turn
// diagnostic events, which is the only durable record of which guard actually spoke.
func firedGuardNames(ctx context.Context, store *db.Store) (map[string]bool, error) {
	rows, err := store.QueryContext(ctx,
		`SELECT details_json FROM turn_diagnostic_events
		 WHERE details_json LIKE '%violations%' AND details_json IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := map[string]bool{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		var details map[string]any
		if err := json.Unmarshal([]byte(raw), &details); err != nil {
			continue
		}
		// Both key spellings are live: guard_violations on the finalize event, violations on the
		// contract events. Reading one and not the other would silently halve the evidence.
		for _, key := range []string{"violations", "guard_violations"} {
			list, ok := details[key].([]any)
			if !ok {
				continue
			}
			for _, entry := range list {
				text, ok := entry.(string)
				if !ok {
					continue
				}
				// "<guard name>: <reason>" -- the name is everything before the first colon.
				if name, _, found := strings.Cut(text, ":"); found {
					out[strings.ToLower(strings.TrimSpace(name))] = true
				}
			}
		}
	}
	return out, rows.Err()
}
