package proc

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// State is a Supervisor's observable lifecycle state.
type State int32

const (
	// StateStarting: a child has been (re)spawned but is not yet health-confirmed.
	StateStarting State = iota
	// StateHealthy: the child is running and its health probe passes.
	StateHealthy
	// StateRestarting: the child exited or failed health and a respawn is pending.
	StateRestarting
	// StateDegraded: consecutive failures crossed the budget; the supervisor keeps
	// retrying at the capped backoff (self-healing) but consumers should treat the
	// child as unavailable until it reports healthy again.
	StateDegraded
	// StateStopped: the supervising context was cancelled; no child is running.
	StateStopped
)

func (s State) String() string {
	switch s {
	case StateStarting:
		return "starting"
	case StateHealthy:
		return "healthy"
	case StateRestarting:
		return "restarting"
	case StateDegraded:
		return "degraded"
	case StateStopped:
		return "stopped"
	default:
		return "unknown"
	}
}

// Default supervision tunables. Exposed as named constants rather than literals
// so the policy is visible and overridable via SupervisorConfig.
const (
	DefaultStartupTimeout = 30 * time.Second
	DefaultHealthInterval = 500 * time.Millisecond
	DefaultRestartBackoff = 1 * time.Second
	DefaultMaxBackoff     = 30 * time.Second
	DefaultRestartBudget  = 5
)

// HealthFunc probes a running child for readiness/liveness. It must return nil
// when the child is serving. proc stays infra-pure: the caller supplies the
// concrete probe (e.g. an HTTP GET /health), so this package never learns the
// child's protocol.
type HealthFunc func(ctx context.Context) error

// SupervisorConfig tunes restart/health behavior. Zero values fall back to the
// Default* constants; Health is required.
type SupervisorConfig struct {
	Health         HealthFunc
	StartupTimeout time.Duration // max time to reach first healthy after a spawn
	HealthInterval time.Duration // poll cadence for Health
	RestartBackoff time.Duration // base backoff, doubled per consecutive failure
	MaxBackoff     time.Duration // backoff ceiling
	RestartBudget  int           // consecutive failures before entering Degraded

	// OnHealthy fires on each transition INTO healthy (initial start and every
	// recovery), OnUnavailable on each transition OUT of healthy (crash/restart/
	// degrade). They let a consumer bind to the child when up and fall back when
	// down. Both are optional and called without locks held.
	OnHealthy     func()
	OnUnavailable func()

	// OnStartError fires when a spawned child exits or times out BEFORE its first
	// healthy, with the child's diagnostic (captured stderr tail / exit reason).
	// OnUnavailable only fires after a process was healthy, so without this a child
	// that never becomes healthy (a crash-loop on load) reports no cause at all and
	// the surface is left stuck at "starting". Optional; called without locks held.
	OnStartError func(diagnostic string)

	// Preflight runs before each spawn. An error means the child must not start now, for example
	// because another process already serves the port the child would bind (#39). The supervisor
	// then spawns nothing, counts a failure so the capped backoff applies, and calls OnStartError
	// with the error once for each run of consecutive refusals. Optional.
	Preflight func(ctx context.Context) error
}

func (c SupervisorConfig) withDefaults() SupervisorConfig {
	if c.StartupTimeout <= 0 {
		c.StartupTimeout = DefaultStartupTimeout
	}
	if c.HealthInterval <= 0 {
		c.HealthInterval = DefaultHealthInterval
	}
	if c.RestartBackoff <= 0 {
		c.RestartBackoff = DefaultRestartBackoff
	}
	if c.MaxBackoff <= 0 {
		c.MaxBackoff = DefaultMaxBackoff
	}
	if c.RestartBudget <= 0 {
		c.RestartBudget = DefaultRestartBudget
	}
	return c
}

// Supervisor keeps one child process alive: it spawns the child, gates on a
// health probe, restarts on unexpected exit with capped exponential backoff, and
// reports state transitions. It is the Restart/Health layer on top of Process,
// used by the embedder sidecar (Process alone serves one-shot/streaming callers).
type Supervisor struct {
	opts Options
	cfg  SupervisorConfig

	state atomic.Int32

	mu      sync.Mutex
	current *Process // the live child, for Diagnostic()/observation
}

// NewSupervisor builds a supervisor. It does not start anything until Run.
func NewSupervisor(opts Options, cfg SupervisorConfig) *Supervisor {
	return &Supervisor{opts: opts, cfg: cfg.withDefaults()}
}

// State returns the current lifecycle state.
func (s *Supervisor) State() State { return State(s.state.Load()) }

// Healthy reports whether the child is currently health-confirmed.
func (s *Supervisor) Healthy() bool { return s.State() == StateHealthy }

// Diagnostic returns the live child's Diagnostic(), or "" if none is running.
func (s *Supervisor) Diagnostic() string {
	s.mu.Lock()
	p := s.current
	s.mu.Unlock()
	if p == nil {
		return ""
	}
	return p.Diagnostic()
}

func (s *Supervisor) setState(st State) { s.state.Store(int32(st)) }

// Run supervises the child until ctx is cancelled, then kills it and returns.
// It blocks; callers run it in their own goroutine (e.g. under the daemon's
// WaitGroup). One supervision loop iteration = spawn → health-gate → wait for
// exit → backoff.
func (s *Supervisor) Run(ctx context.Context) {
	defer s.setState(StateStopped)

	failures := 0
	refused := false
	for {
		if ctx.Err() != nil {
			return
		}
		s.setState(stateForFailures(failures, s.cfg.RestartBudget))

		if err := s.preflight(ctx); err != nil {
			if !refused && ctx.Err() == nil && s.cfg.OnStartError != nil {
				s.cfg.OnStartError(err.Error())
			}
			refused = true
			failures++
			if !sleep(ctx, backoffFor(failures, s.cfg)) {
				return
			}
			continue
		}
		refused = false

		healthy := s.runOnce(ctx)
		if healthy {
			failures = 0
		} else {
			failures++
		}

		if ctx.Err() != nil {
			return
		}
		if !sleep(ctx, backoffFor(failures, s.cfg)) {
			return
		}
	}
}

// preflight runs the optional Preflight check.
func (s *Supervisor) preflight(ctx context.Context) error {
	if s.cfg.Preflight == nil {
		return nil
	}
	return s.cfg.Preflight(ctx)
}

// runOnce spawns one child, waits for it to become healthy, then blocks until it
// exits or ctx is cancelled. Returns true if the child reached healthy at least
// once this iteration (so the failure counter can reset).
func (s *Supervisor) runOnce(ctx context.Context) (becameHealthy bool) {
	p, err := Start(ctx, s.opts)
	if err != nil {
		return false
	}
	s.mu.Lock()
	s.current = p
	s.mu.Unlock()
	defer func() {
		_ = p.Close()
		s.mu.Lock()
		s.current = nil
		s.mu.Unlock()
	}()

	if !s.waitHealthy(ctx, p) {
		// Surface WHY the child never reached healthy (captured stderr tail / exit
		// reason). Skip on ctx cancellation — that's an orderly shutdown, not a fault.
		if ctx.Err() == nil && s.cfg.OnStartError != nil {
			s.cfg.OnStartError(p.Diagnostic())
		}
		return false // exited before healthy, ctx cancelled, or startup timed out
	}
	s.setState(StateHealthy)
	healthyAt := time.Now()
	fire(s.cfg.OnHealthy)

	// Healthy: hold until the child crashes or we're told to stop. Either way the
	// child is no longer serving, so signal OnUnavailable symmetrically — a
	// consumer that bound on OnHealthy must unbind on shutdown too, not just on a
	// crash, or it is left pointing at a reaped child.
	select {
	case <-p.Done():
		s.setState(StateRestarting)
	case <-ctx.Done():
	}
	fire(s.cfg.OnUnavailable)
	// "Became healthy" must mean SERVED, not "answered one probe". A child that passes a single
	// health check and dies is a crash-loop, and reporting it as success resets Run's failure
	// counter, so backoffFor(0) returns 0 and the next start is immediate. That is how a child
	// losing a port bind span at ~11 restarts/second: it lived just long enough to be probed once
	// (KOP-149 (#386)). Requiring a minimum served duration makes the existing capped backoff reachable for
	// every fast-failing child, whoever happens to be answering the port.
	//
	// Orderly shutdown is exempt: on ctx cancellation the child was stopped rather than failing.
	if ctx.Err() == nil && time.Since(healthyAt) < minHealthyForSuccess {
		return false
	}
	return true
}

// minHealthyForSuccess is how long a child must stay healthy before its run counts as a success and
// clears the failure counter. Short enough that a genuinely serving child is never penalised for a
// brief startup blip, long enough that a process which dies right after its first passing probe is
// recognised as the crash-loop it is.
const minHealthyForSuccess = 2 * time.Second

// waitHealthy polls the health probe until it passes, the child exits, ctx is
// cancelled, or the startup deadline elapses.
func (s *Supervisor) waitHealthy(ctx context.Context, p *Process) bool {
	deadline := time.NewTimer(s.cfg.StartupTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(s.cfg.HealthInterval)
	defer ticker.Stop()

	for {
		// Liveness gates the probe, in both directions. The health check tests a PORT, and nothing
		// in its answer identifies WHO answered: when a foreign process holds that port - an
		// orphan from a previous run, a second tool, a crashed daemon's leftover child - a probe
		// passes while our own child is already dead. runOnce then reports becameHealthy, Run
		// resets the failure counter, backoffFor(0) returns 0, and the supervisor respawns
		// immediately and forever. The capped exponential backoff is correct code this path could
		// never reach: measured at ~11 restarts/second, 847 flap callbacks in three minutes, and a
		// concurrent consumer of the same endpoint starved to zero progress, all while the daemon
		// logged that the route was live (KOP-149 (#386)).
		//
		// So check the child BEFORE trusting a passing probe, and again after, since it can exit
		// while the probe is in flight. A dead child is never the thing answering.
		select {
		case <-p.Done():
			return false
		default:
		}
		if s.cfg.Health(ctx) == nil {
			select {
			case <-p.Done():
				return false
			default:
				return true
			}
		}
		select {
		case <-p.Done():
			return false
		case <-ctx.Done():
			return false
		case <-deadline.C:
			return false
		case <-ticker.C:
		}
	}
}

func stateForFailures(failures, budget int) State {
	if failures >= budget {
		return StateDegraded
	}
	if failures > 0 {
		return StateRestarting
	}
	return StateStarting
}

// backoffFor is capped exponential backoff: base << (failures-1), ceilinged at
// MaxBackoff. Zero when there have been no failures (immediate first start).
func backoffFor(failures int, cfg SupervisorConfig) time.Duration {
	if failures <= 0 {
		return 0
	}
	d := cfg.RestartBackoff
	for i := 1; i < failures && d < cfg.MaxBackoff; i++ {
		d *= 2
	}
	if d > cfg.MaxBackoff {
		d = cfg.MaxBackoff
	}
	return d
}

// sleep waits for d or ctx cancellation; returns false if ctx was cancelled.
func sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func fire(f func()) {
	if f != nil {
		f()
	}
}

// portProbeTimeout bounds the loopback dial in PortFree. A listener on loopback accepts at once,
// so the bound only matters when nothing answers.
const portProbeTimeout = 500 * time.Millisecond

// PortFree returns a Preflight check that refuses to start a child while another process listens
// on the loopback port the child would bind (#39). A health probe cannot make this check: it tests
// the port, and a foreign server answers it as well as the child would.
func PortFree(port int) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		d := net.Dialer{Timeout: portProbeTimeout}
		conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			return nil
		}
		_ = conn.Close()
		return fmt.Errorf("port %d already has a listener that this supervisor did not start; the child stays down until the port is free", port)
	}
}
