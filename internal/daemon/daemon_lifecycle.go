package daemon

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/kardianos/service"
	"github.com/rs/zerolog/log"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/api"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/listen"
	"roboticus/internal/teaming"
)

// shutdownDrainMargin is the settling slack the shutdown drain allows on top of the listen barge-in
// quiesce budget: time for the barge-in dispatch goroutine to observe its cancelled turn's return and
// call dispatchWG.Done, and for the listen session's Run to unwind, after the turn itself has settled.
const shutdownDrainMargin = 5 * time.Second

// shutdownDrainTimeout bounds the wait for tracked worker goroutines to finish before Stop proceeds to
// close the store, MCP connections, and browser. It must be at least the listen barge-in quiesce
// budget: a barge-in-interrupted turn can legitimately run that long reaping its process group before
// its dispatch goroutine returns, and the listen session is joined to the same WaitGroup this waits on.
// If the drain gave up sooner (the previous fixed 15s did, against a 30s quiesce budget), Stop would
// close those shared connections out from under a turn still using them - the very race the listen
// session's dispatch drain exists to prevent, reopened by an outer deadline that undercut it.
// bgWorkerDrainTimeout bounds the pre-cancel drain. Named rather than inline: it is the
// window in which queued background work -- an inbound message already taken off the wire,
// post-turn memory ingest, embeddings, checkpoints -- gets to finish before shutdown
// cancellation reaches it.
const bgWorkerDrainTimeout = 5 * time.Second

const shutdownDrainTimeout = listen.DefaultQuiesceTimeout + shutdownDrainMargin

// Start implements service.Interface. Called by the OS service manager.
func (d *Daemon) Start(s service.Service) error {
	// Final boot step: HTTP server starting (
	bootStep(12, 12, "HTTP server starting")
	announceAPIBind(apiServerConfigFrom(d.cfg))

	// v1.0.6: surface any system warnings (config-defaults-used,
	// ambient DB creation, etc.) right before "Ready" so the
	// foreground operator sees them at the moment they're most
	// likely to act on them. The warnings are also persisted in
	// the system-warnings collector for the dashboard banner.
	if rawWarnings := core.SystemWarningsSnapshot(); len(rawWarnings) > 0 {
		views := make([]SystemWarningView, len(rawWarnings))
		for i, w := range rawWarnings {
			views[i] = SystemWarningView{Title: w.Title, Detail: w.Detail, Remedy: w.Remedy}
		}
		bootSystemWarningsBanner(views)
	}

	bootReady(time.Since(d.startupStart))

	// v1.0.6: write the PID file so `roboticus daemon stop` can find
	// us via SIGTERM without reaching for launchctl/systemctl. Failure
	// to write is logged but does not block startup — the daemon can
	// still serve requests, the operator just won't be able to use
	// the PID-file path of `daemon stop` (they can still kill -9 or
	// use the OS service manager). Surfacing the failure rather than
	// burying it is what makes operator triage tractable.
	// The instance lock comes BEFORE the PID file and, unlike it, is fatal. A PID file that cannot
	// be written costs the operator a convenient `daemon stop`; a second instance running against
	// the same state.db costs correctness -- the wallet's spend serialization is an in-process mutex
	// that assumes it is the only writer, and the database is opened single-writer for the same
	// reason. Refusing to start is the cheap outcome here.
	if err := AcquireInstanceLock(d.pidFilePath); err != nil {
		return err
	}

	if err := WritePIDFile(d.pidFilePath); err != nil {
		log.Warn().
			Err(err).
			Str("path", d.pidFilePath).
			Msg("could not write pid file; `roboticus daemon stop` will fall back to OS service manager (which may not work for foreground/serve invocations)")
	} else {
		log.Info().Str("path", d.pidFilePath).Int("pid", os.Getpid()).Msg("pid file written")
	}

	// Reuse the context the BUILDER created (see phaseInfra). Minting a second one here is what
	// orphaned bgWorker's tree from the daemon's: the worker had already been constructed against
	// the builder's context by the time Start ran. Only fall back for a daemon assembled without
	// the builder (tests), which must still be cancellable.
	if d.runtimeCtx == nil || d.cancel == nil {
		builtCtx, builtCancel := context.WithCancel(context.Background())
		d.cancel = builtCancel
		d.runtimeCtx = builtCtx
	}
	ctx := d.runtimeCtx

	// Expose runtime chat-sidecar restart to the dashboard controls (install / enable /
	// disable) so an installed or toggled model activates without a daemon restart.
	if d.appState != nil {
		d.appState.RestartChatSidecar = d.RestartChatSidecar
		// Expose bundled-sidecar quiesce/resume so `upgrade all` can free the mapped
		// embedder/bin files (the locked DLL on Windows) around an in-place runtime
		// extract without a manual daemon stop.
		d.appState.QuiesceRuntimeForUpgrade = func(ctx context.Context) []string {
			return d.QuiesceForUpgrade(ctx).names()
		}
		d.appState.ResumeRuntimeForUpgrade = d.ResumeForUpgrade
		d.appState.LaunchEyesWindow = d.RelaunchEyesWindow
		d.appState.LatestCameraFrame = d.LatestCameraFrameJPEG
		d.appState.RememberFace = func(ctx context.Context, name string, box *[4]float64) (string, error) {
			fp, err := d.RememberCurrentFaceAtBox(ctx, name, box)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Remembered %s (%d sample(s))", fp.Name, fp.SampleCount), nil
		}
		d.appState.ListFaces = func() []api.KnownFaceSummary {
			fps := d.ListKnownFaces()
			out := make([]api.KnownFaceSummary, 0, len(fps))
			for _, fp := range fps {
				updated := ""
				if !fp.UpdatedAt.IsZero() {
					updated = fp.UpdatedAt.UTC().Format(time.RFC3339)
				}
				out = append(out, api.KnownFaceSummary{
					Name:        fp.Name,
					SampleCount: fp.SampleCount,
					UpdatedAt:   updated,
					Thumbnail:   fp.Thumbnail,
				})
			}
			return out
		}
		d.appState.ForgetFace = d.ForgetKnownFace
	}
	if d.tools != nil {
		d.tools.Register(agenttools.NewRememberFaceTool(d))
		if d.cfg != nil && d.cfg.A2A.Enabled && len(d.cfg.A2A.Peers) > 0 {
			selfName := strings.TrimSpace(d.cfg.Agent.Name)
			if selfName == "" {
				selfName = "roboticus"
			}
			rt := &agenttools.TeamingRuntime{
				Config: func() core.A2AConfig {
					if d.cfgHolder != nil {
						if cur := d.cfgHolder.Current(); cur != nil {
							return cur.A2A
						}
					}
					if d.cfg != nil {
						return d.cfg.A2A
					}
					return core.A2AConfig{}
				},
				Client: &teaming.Client{
					SelfName: selfName,
					Store:    d.store,
				},
			}
			d.tools.Register(&agenttools.ListPeersTool{Runtime: rt})
			d.tools.Register(&agenttools.DelegateToPeerTool{Runtime: rt})
			d.tools.Register(&agenttools.QueryPeerMemoryTool{Runtime: rt})
			d.tools.Register(&agenttools.ShareWithPeerTool{Runtime: rt})
			d.tools.Register(&agenttools.TransferPeerArtifactTool{Runtime: rt})
		}
		if d.store != nil {
			d.tools.Register(&agenttools.ManageCommitmentTool{
				Repo: db.NewAgencyCommitmentRepository(d.store),
			})
		}
	}

	log.Info().Str("agent", d.cfg.Agent.Name).Str("platform", service.Platform()).Int("port", d.cfg.Server.Port).Msg("roboticus starting")
	d.lifecycleMu.Lock()
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer d.lifecycleMu.Unlock()
		d.run(ctx)
	}()
	return nil
}

// Stop implements service.Interface. Called by the OS service manager on shutdown.
func (d *Daemon) Stop(s service.Service) error {
	// Immediate, visible feedback the moment the stop signal arrives, so a
	// foreground operator who hit Ctrl-C sees we are shutting down instead of
	// "^C" then silence while graceful drain runs (which only logs).
	bootShutdown()
	log.Info().Msg("roboticus stopping")

	// Mark shutdown BEFORE anything else so late wg.Add sites (the agency
	// evaluation loop, restartable via WS control) refuse to register new
	// workers once we head toward wg.Wait().
	d.stopping.Store(true)

	// Stop any armed upgrade auto-resume timer so it can't fire a sidecar relaunch
	// (wg.Add) after wg.Wait below. Paired with the stopping guard in ResumeForUpgrade.
	d.cancelQuiesceTimer()

	// Persist working memory before shutdown — like going to sleep.
	// Must happen before context cancellation.
	if d.memMgr != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		d.memMgr.PersistWorkingMemory(shutdownCtx)
		cancel()
	}

	d.logInFlightTurnsOnShutdown()
	d.stopBackgroundWork()
	d.stopOmniSidecar()

	// Startup registers subsystem goroutines asynchronously. Wait until that
	// registration path completes before waiting on the worker group; sync.WaitGroup
	// requires Add calls to finish before Wait begins.
	d.waitForStartupRegistration()

	// Barrier against the agency loop's wg.Add: after this, any in-flight
	// applyAgencyRuntimeConfig has finished its (tracked) Add, and any later one
	// observes stopping==true and skips Add — so wg.Wait below can't race a new
	// Add. Pairs with the stopping check in startAgencyEvaluationLoopLocked.
	d.agencyLoopMu.Lock()
	d.agencyLoopMu.Unlock() //nolint:staticcheck // intentional lock/unlock barrier

	drained := d.waitForWorkers(shutdownDrainTimeout)

	// The background worker was drained above, before d.cancel().

	// Close MCP server connections so their subprocess children are killed and
	// reaped. StdioTransport binds child lifetime to an explicit Close (not the
	// daemon context), so without this the children outlive the daemon. Done
	// after the worker pool drains so no in-flight turn is still using a
	// connection; each Close blocks until its child is reaped and drained.
	if d.appState != nil && d.appState.MCP != nil {
		d.appState.MCP.CloseAll()
	}

	// Stop the managed browser so its CDP session (and any spawned child process)
	// is released. Lazy-started on first tool use, so it may never have run — Stop
	// is a no-op when it is not running. Done after the worker pool drains so no
	// in-flight turn is still actuating the browser.
	if d.appState != nil && d.appState.Browser != nil && d.appState.Browser.IsRunning() {
		if err := d.appState.Browser.Stop(); err != nil {
			log.Warn().Err(err).Msg("failed to stop managed browser on shutdown")
		}
	}

	// Drain error bus last — it processes events from all other subsystems,
	// so it must be the last to shut down.
	if d.errBus != nil {
		d.errBus.Drain(3 * time.Second)
	}

	d.closeStoreIfDrained(drained)

	// v1.0.6: remove PID file as the FINAL cleanup step so `roboticus
	// daemon stop` (which polls liveness via the PID file) sees a
	// clean state immediately after we exit. RemovePIDFile is
	// idempotent — missing-file is not an error — so a kill -9 that
	// bypassed Stop entirely won't cause the next graceful shutdown
	// to fail at this step.
	if d.pidFilePath != "" {
		if err := RemovePIDFile(d.pidFilePath); err != nil {
			log.Warn().Err(err).Str("path", d.pidFilePath).Msg("failed to remove pid file on shutdown; next start may report stale-pid warning")
		}
	}
	// Exiting would release this anyway -- that is what makes it crash-safe -- but an orderly
	// release lets a test, or a restart inside one process, take it again immediately.
	ReleaseInstanceLock()
	return nil
}

func (d *Daemon) waitForStartupRegistration() {
	d.lifecycleMu.Lock()
	defer d.lifecycleMu.Unlock()
}

// RunInteractive runs the daemon in the foreground (not as a service).
// Used for development or when --foreground is passed.
func (d *Daemon) RunInteractive() error {
	svc, err := service.New(d, ServiceConfig())
	if err != nil {
		return fmt.Errorf("daemon: create service: %w", err)
	}
	return svc.Run()
}

// stopBackgroundWork drains the background worker and THEN cancels the runtime context.
//
// THE ORDER IS THE INVARIANT, and it is extracted into its own method so it can be tested as
// one. Both premortems constrain it and only this order satisfies both:
//
//   - the earlier finding: shutdown cancellation MUST reach in-flight work, so the worker
//     stays rooted in the runtime context (bgworker_context_test.go pins that)
//   - v1.7.0's DOMAIN/INTEGRITY finding: cancelling FIRST makes Drain dead code, because every
//     worker goroutine returns on ctx.Done and dropQueuedTasks discards the queue
//
// Detaching the worker from the runtime context satisfies the second and silently re-breaks
// the first; that was tried and reverted. A property held by the order of two lines is exactly
// the kind a later edit undoes, so it is guarded rather than commented.
//
// What is at stake is not abstract: the poller POPS an inbound message off the adapter and
// only THEN submits it, so a dropped submit loses a message already taken off the wire — the
// user gets no answer and no error.
func (d *Daemon) stopBackgroundWork() {
	// Drained FIRST, and drained rather than cancelled: a rejected reload writes
	// the last-good config back over the rejected one, so a shutdown that only
	// cancels can exit part-way through that write and leave the operator's
	// config file half-written. Stopping it before the worker drain also means
	// no config change can land on a subsystem that is already going away.
	if d.configWatcher != nil {
		d.configWatcher.Stop()
	}
	if d.bgWorker != nil {
		d.bgWorker.Drain(bgWorkerDrainTimeout)
	}
	if d.cancel != nil {
		d.cancel()
	}
}

// waitForWorkers waits up to timeout for the tracked worker goroutines and
// reports whether they all finished.
func (d *Daemon) waitForWorkers(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		d.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		log.Info().Msg("graceful shutdown complete")
		return true
	case <-time.After(timeout):
		log.Warn().Dur("timeout", timeout).Msg("shutdown timed out")
		return false
	}
}

// closeStoreIfDrained closes the store only when no worker can still use it.
// After a drain timeout a live goroutine may still run a query, and closing
// the store under it is a use-after-close (KOP-440). The process exit that
// follows releases the database file, and SQLite's journal keeps it whole.
func (d *Daemon) closeStoreIfDrained(drained bool) {
	if !drained {
		log.Error().Msg("store close skipped: worker goroutines still running after the drain timeout")
		return
	}
	_ = d.store.Close()
}
