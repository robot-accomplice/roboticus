package daemon

import (
	"context"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"roboticus/internal/agency"
	"roboticus/internal/agent"
	"roboticus/internal/agent/memory"
	"roboticus/internal/agent/policy"
	"roboticus/internal/agent/skills"
	"roboticus/internal/api"
	"roboticus/internal/audiocapture"
	"roboticus/internal/camera"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/errbus"
	"roboticus/internal/keystore"
	"roboticus/internal/llm"
	"roboticus/internal/omni"
	"roboticus/internal/pipeline"
	"roboticus/internal/proc"
	"roboticus/internal/voice"
)

// Daemon manages the lifecycle of all roboticus subsystems.
// Implements kardianos/service.Interface for cross-platform service management
// (systemd on Linux, launchd on macOS, SCM on Windows).
type Daemon struct {
	cfg         *core.Config
	cfgHolder   *core.ConfigHolder
	fallbackCfg core.ConfigHolder
	configPath  string
	store       *db.Store
	// ks is the operator's keystore. Held so the maintenance heartbeat's capability domain can read
	// the OAuth grants it checks for expiry -- an expired grant is otherwise invisible until the
	// agent reaches for that server's tool mid-task (KOP-94 (#328)).
	ks       *keystore.Keystore
	llm      *llm.Service
	pipe     pipeline.Runner
	router   *channel.Router
	appState *api.AppState
	// approvalMgr is the shared approval manager (also held by the executor and API routes).
	// The yield-resume reconciler uses it to restore a persisted approval into memory before
	// re-running a suspended turn after a restart. nil outside the daemon build.
	approvalMgr    *policy.ApprovalManager
	eventBus       *api.EventBus
	bgWorker       *core.BackgroundWorker
	errBus         *errbus.ErrorBus
	inboundDeduper inboundMessageClaimer
	embedClient    *llm.EmbeddingClient
	// vaultScan memoizes the scanned Obsidian vault across agency-service rebuilds so an
	// agency-config-apply reuses the boot scan instead of re-walking the filesystem — which on a
	// wedged vault path would otherwise abandon another goroutine on the un-cancelable open per
	// reconfig. Bounds the documented residual to one in-flight scan per process/path.
	vaultScan         *vaultScanCache
	embedderSidecar   atomic.Pointer[proc.Supervisor]
	chatSidecar       atomic.Pointer[proc.Supervisor]
	controllerSidecar atomic.Pointer[proc.Supervisor]
	// whisperSidecar supervises the bundled whisper.cpp speech-to-text process;
	// whisperSidecarStatus records why an ENABLED sidecar is not being supervised at
	// all (artifacts missing, endpoint held by another process), so readiness can say
	// which of the two it is instead of reporting one empty string for both. See
	// WhisperSidecarState.
	whisperSidecar       atomic.Pointer[proc.Supervisor]
	whisperSidecarStatus atomic.Pointer[string]
	// Chat-sidecar runtime lifecycle: stop+done track the current sidecar so it can be
	// stopped-and-waited before relaunching (RestartChatSidecar) — activating an
	// installed/enabled model without a daemon restart. chatSidecarMu guards the two
	// fields; chatSidecarRestartMu serializes whole restarts so two can't race the port.
	chatSidecarMu        sync.Mutex
	chatSidecarRestartMu sync.Mutex
	// gpuProvisionInFlight guards the async a-la-carte GPU-backend provisioner so only one
	// background fetch runs at a time (see maybeProvisionPreferredGPUBackend).
	gpuProvisionInFlight atomic.Bool
	// chatSidecarStartFailed records that the current chat sidecar failed to reach healthy
	// AFTER GGUF provisioning completed, so the async GPU provisioner can hot-restart onto
	// the newly provisioned GPU binary instead of waiting indefinitely on a dead CPU start.
	chatSidecarStartFailed atomic.Bool
	chatSidecarStop        context.CancelFunc
	chatSidecarDone        chan struct{}
	// Embedder-sidecar runtime lifecycle, mirroring the chat fields: stop+done track
	// the current embedder sidecar so it can be stopped-and-waited independently of
	// full daemon shutdown. This is what lets QuiesceBundledSidecars free the mapped
	// embedder/bin files (libomp140.x86_64.dll on Windows) during an upgrade.
	embedderSidecarMu   sync.Mutex
	embedderSidecarStop context.CancelFunc
	embedderSidecarDone chan struct{}
	// Controller-sidecar runtime lifecycle (KOP-59), mirroring the embedder fields
	// so QuiesceBundledSidecars can stop-and-wait it cleanly during upgrades.
	controllerSidecarMu   sync.Mutex
	controllerSidecarStop context.CancelFunc
	controllerSidecarDone chan struct{}
	// toolEmbedMu coalesces overlapping tool-descriptor embedding passes into one
	// in-flight pass plus at most one queued follow-up pass (#40).
	toolEmbedMu      sync.Mutex
	toolEmbedRunning bool
	toolEmbedPending bool
	// runtimeSignOnce guards the pre-spawn macOS self-heal that ad-hoc re-signs the
	// bundled llama.cpp runtime binaries (shared by both sidecars). Once per daemon
	// lifetime is enough — both sidecars resolve the same bin dir. See
	// ensureBundledRuntimeSigned.
	runtimeSignOnce sync.Once
	// Upgrade quiesce state: an `upgrade all` control call stops the bundled
	// sidecars and arms quiesceTimer to auto-resume quiesceRec if the CLI never
	// sends the resume (crash/kill mid-extract). Guarded by quiesceMu.
	quiesceMu     sync.Mutex
	quiesceTimer  *time.Timer
	quiesceRec    sidecarQuiesceRecord
	memMgr        *memory.Manager
	retriever     *memory.Retriever
	skillInv      *skillInventory
	agencySvc     *agency.Service
	agencyRunner  pipeline.Runner
	configWatcher *core.ConfigWatcher

	startupStart       time.Time
	runtimeCtx         context.Context
	errBusCancel       context.CancelFunc
	cancel             context.CancelFunc
	wg                 sync.WaitGroup
	lifecycleMu        sync.Mutex
	agencyLoopMu       sync.Mutex
	agencyLoopCancel   context.CancelFunc
	agencyTriggerCh    chan struct{}
	agencyLoopID       int64
	listenMu           sync.Mutex
	listenCancel       context.CancelFunc
	listenBaseCtx      context.Context
	listenActiveCfg    core.ListenConfig
	listenRunning      bool
	eyesWindowLaunched bool
	eyesWindowCmd      *exec.Cmd
	cameraStream       *camera.LiveStream
	cameraActive       bool
	faceRecognizer     *camera.FaceRecognizer
	lastSeenPerson     string
	lastSeenAt         time.Time
	omniMu             sync.Mutex
	omniSidecar        *omni.Sidecar
	omniClient         *omni.Client
	omniInited         bool
	omniCnt            int
	omniOutputDir      string
	listenMuteUntilNs  atomic.Int64
	standingBlockState *agency.StandingBlockTracker
	fundingNotifier    *fundingNotificationLatch
	// tools is the fully registered tool surface. Retained so maintenance can check the operator's
	// approval gates against the REAL tool set: a gated_tools entry naming a tool that does not
	// exist reads as protection while gating nothing, and only the live registry can reveal that.
	tools *agent.ToolRegistry
	// stopping is set true at the very start of Stop(), before wg.Wait(). The
	// agency evaluation loop can be (re)started at any time by a WebSocket
	// control message (applyAgencyRuntimeConfig -> wg.Add), so the Add site
	// checks this under agencyLoopMu and Stop takes an agencyLoopMu barrier after
	// setting it — together preventing a wg.Add after wg.Wait (which panics).
	stopping atomic.Bool

	// listenProviderOverride and listenTranscriberOverride inject fakes so
	// startListenSession's real wiring (the Enabled gate, provider/transcriber
	// resolution, the runListenSession call, and the capture-gated start log) runs
	// end to end in tests without opening the physical microphone or a real speech
	// backend. Both are nil in production, where the OS-gated ffmpeg provider and the
	// configured transcriber are built instead.
	listenProviderOverride    audiocapture.Provider
	listenTranscriberOverride voice.Transcriber

	// pidFilePath is the resolved location for the v1.0.6 PID file.
	// Set in New() from cfg.Daemon.PIDFile (or the default path
	// returned by PIDFilePath). Daemon.Start writes os.Getpid() here
	// after the HTTP server is ready; Daemon.Stop removes it as the
	// last cleanup step. The PID file is what `roboticus daemon
	// stop` reads to find a running daemon without re-booting the
	// 12-step subsystem stack.
	pidFilePath string
}

// Router returns the channel router for adapter registration.
func (d *Daemon) Router() *channel.Router { return d.router }

func mergeLoadedSkills(base, extra []*skills.Skill) []*skills.Skill {
	if len(extra) == 0 {
		return base
	}
	merged := append([]*skills.Skill{}, base...)
	seen := make(map[string]struct{}, len(merged))
	for _, skill := range merged {
		if skill == nil {
			continue
		}
		key := strings.TrimSpace(skill.SourcePath)
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(skill.Name()))
		}
		if key != "" {
			seen[key] = struct{}{}
		}
	}
	for _, skill := range extra {
		if skill == nil {
			continue
		}
		key := strings.TrimSpace(skill.SourcePath)
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(skill.Name()))
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		merged = append(merged, skill)
	}
	return merged
}
