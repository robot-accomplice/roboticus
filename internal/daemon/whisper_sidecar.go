package daemon

import (
	"context"
	"net"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/proc"
)

const (
	// whisperSidecarDirName is the instance-local directory holding the bundled
	// whisper.cpp artifacts: bin/whisper-server and the pinned ggml model. It is
	// separate from the embedder dir because whisper.cpp is a different engine with a
	// different binary and a different model family, and because the in-place runtime
	// upgrade that quiesces the llama.cpp sidecars must not sweep whisper's files.
	whisperSidecarDirName = "whisper"
	// whisperServerBinaryName is the whisper.cpp HTTP server executable.
	whisperServerBinaryName = "whisper-server"

	// whisperSidecarStateUnprovisioned / whisperSidecarStateBlocked are the readiness
	// values for a sidecar that is ENABLED but not running, so the surface can say why
	// instead of reporting the same empty string a disabled sidecar reports.
	// Unprovisioned: the binary or the pinned model is not on disk. Blocked: the
	// artifacts are there but the daemon could not take ownership of the endpoint.
	// They cross the daemon->view boundary as plain strings alongside proc's own state
	// names, and must not collide with them.
	whisperSidecarStateUnprovisioned = "unprovisioned"
	whisperSidecarStateBlocked       = "blocked"

	// whisperSidecarHealthTimeout bounds a single health probe so a hung
	// whisper-server cannot stall the supervisor's health poll.
	whisperSidecarHealthTimeout = 3 * time.Second
)

// whisperSidecarBinaryPath is where the bundled whisper-server lives, instance-local
// so a --config test instance never runs the operator's production sidecar. Like
// llama-server it is installed by packaging rather than downloaded at runtime: absent
// binary means the sidecar stays down and says so.
func whisperSidecarBinaryPath(cfg *core.Config) string {
	name := whisperServerBinaryName
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(core.InstanceDir(cfg), whisperSidecarDirName, "bin", name)
}

// whisperSidecarModelPath is where the pinned ggml model is provisioned to. The
// filename is flattened through llm.SafeArtifactBasename for the same reason the GGUF
// destination is: spec.File comes from a remote catalog and must never escape the
// directory it is joined onto.
func whisperSidecarModelPath(cfg *core.Config, spec core.WhisperSpec) string {
	return filepath.Join(core.InstanceDir(cfg), whisperSidecarDirName, llm.SafeArtifactBasename(spec.File))
}

// whisperModelSpec reads a WhisperSpec as the pinned-download spec ProvisionGGUF
// takes. Despite its name ProvisionGGUF is a generic checksummed fetch - pinned
// repo/revision/file (or a self-contained URL) verified by SHA256, streamed to a temp
// file and renamed into place only on match - which is exactly the whisper model's
// trust boundary too, so this reuses it rather than shipping a second downloader with
// a second set of fail-closed rules to keep correct. Size is left zero: WhisperSpec
// pins no byte count, and ProvisionGGUF skips the size pre-check when it is unset
// (the SHA256 is the binding control either way).
func whisperModelSpec(spec core.WhisperSpec) llm.GGUFSpec {
	return llm.GGUFSpec{
		Repo:     spec.Repo,
		Revision: spec.Revision,
		File:     spec.File,
		SHA256:   spec.SHA256,
		URL:      spec.URL,
	}
}

// whisperServerArgs builds the whisper-server invocation: load the pinned ggml model
// and serve on the daemon-private upstream loopback port. The transcriber never talks
// to this port directly - only the attesting endpoint in whisper_attest.go does.
func whisperServerArgs(modelPath string, port int) []string {
	return []string{
		"-m", modelPath,
		"--host", llm.SidecarHost,
		"--port", strconv.Itoa(port),
	}
}

// startWhisperSidecar launches the bundled whisper.cpp sidecar when [voice]
// whisper_sidecar_enable is on AND the pinned spec is complete AND whisper-server is
// provisioned. It is a no-op otherwise, so an install that never enabled it keeps its
// exact behavior - the same disabled-by-default, degrade-not-regress posture as the
// embedder and chat sidecars. The model provisioning and the supervised process run on
// the daemon runtime context under its WaitGroup, so shutdown reaps them.
//
// A refusal here is quiet in the sense that the daemon keeps serving everything else,
// but never silent: it logs the cause and records a readiness value (see
// WhisperSidecarState) so the reason is on a surface rather than only in a log line.
func (d *Daemon) startWhisperSidecar(ctx context.Context) {
	if d.cfg == nil || !d.cfg.Voice.WhisperSidecarEnable {
		return
	}
	spec := d.cfg.Voice.WhisperSidecarSpec()
	if !spec.IsConfigured() {
		// Config validation rejects enable=true with an incomplete spec, so reaching here
		// means a hand-edited or partially-migrated config got past it. Provisioning from
		// a half-pinned spec would defeat the SHA256 control, so refuse.
		log.Warn().Msg("whisper sidecar is enabled but its pinned spec is incomplete; the sidecar stays down (run `roboticus config validate`)")
		d.setWhisperSidecarStatus(whisperSidecarStateUnprovisioned)
		return
	}
	binPath := whisperSidecarBinaryPath(d.cfg)
	healed, err := llm.EnsureSidecarBinaryExecutable(binPath)
	if err != nil {
		log.Warn().Str("path", binPath).Err(err).
			Msg("whisper sidecar is enabled but whisper-server is not provisioned/usable; speech-to-text stays unavailable")
		d.setWhisperSidecarStatus(whisperSidecarStateUnprovisioned)
		return
	}
	if healed {
		log.Warn().Str("path", binPath).Msg("whisper-server was not executable (stripped exec bit from install/upgrade); restored 0755")
	}
	// Deliberately NOT routed through ensureBundledRuntimeSigned: that is a one-shot
	// guarded by runtimeSignOnce and owned by the llama.cpp runtime directory, so
	// consuming it here would leave llama-server's own binaries unsigned. Signing the
	// whisper runtime belongs with the packaging step that installs it.
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		d.runWhisperSidecar(ctx, binPath, spec)
	}()
}

// runWhisperSidecar provisions the pinned model, takes ownership of the
// transcriber-facing endpoint, then supervises whisper-server on the private upstream
// port until ctx is cancelled. The supervisor restarts a crashed child behind that
// stable port, so a whisper-server that dies recovers without a daemon restart and
// without the transcriber ever changing where it points.
func (d *Daemon) runWhisperSidecar(ctx context.Context, binPath string, spec core.WhisperSpec) {
	modelPath := whisperSidecarModelPath(d.cfg, spec)
	if err := llm.ProvisionGGUF(ctx, whisperModelSpec(spec), modelPath, provisionHTTPClient(), func(msg string) {
		log.Info().Str("whisper_sidecar", "provision").Msg(msg)
	}, nil); err != nil {
		log.Error().Str("model", spec.File).Err(err).
			Msg("whisper sidecar model provisioning failed; speech-to-text stays unavailable")
		d.setWhisperSidecarStatus(whisperSidecarStateUnprovisioned)
		return
	}

	// Bind the attesting endpoint BEFORE spawning whisper-server. If the port is held
	// by something else, that foreign listener is exactly what the transcriber would
	// otherwise talk to, so fail loud and run nothing rather than leave a process
	// running behind an endpoint this daemon does not own.
	attestPort := llm.WhisperSidecarPort()
	ln, err := net.Listen("tcp", net.JoinHostPort(llm.SidecarHost, strconv.Itoa(attestPort)))
	if err != nil {
		log.Error().Int("port", attestPort).Err(err).
			Msg("whisper sidecar could not take ownership of its loopback endpoint (another process holds it); the sidecar stays down")
		d.setWhisperSidecarStatus(whisperSidecarStateBlocked)
		return
	}

	upstreamPort := llm.WhisperUpstreamPort()
	sup := proc.NewSupervisor(
		proc.Options{
			Command:     binPath,
			Args:        whisperServerArgs(modelPath, upstreamPort),
			Env:         sidecarLibraryEnv(binPath), // reused: DYLD/LD_LIBRARY_PATH for the bundled libs
			StderrLimit: proc.DefaultStderrLimit,
			Sandbox:     d.cfg.SandboxApplier(),
		},
		proc.SupervisorConfig{
			Health: func(hctx context.Context) error { return probeWhisperUpstream(hctx, upstreamPort) },
			OnHealthy: func() {
				log.Info().Str("model", spec.ModelName).Int("port", attestPort).
					Msg("bundled whisper sidecar serving; speech-to-text is live on the daemon-owned endpoint")
			},
			OnUnavailable: func() {
				log.Warn().Msg("bundled whisper sidecar unavailable; speech-to-text is down until it recovers")
			},
			OnStartError: func(diagnostic string) {
				log.Error().Str("model", spec.File).Str("whisper_server", diagnostic).
					Msg("bundled whisper sidecar failed to start; the model never became reachable")
			},
		},
	)
	d.whisperSidecar.Store(sup)

	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		d.serveWhisperAttest(ctx, ln, sup, spec.ModelName, upstreamPort)
	}()
	sup.Run(ctx)
}

// probeWhisperUpstream is the supervisor health probe: a bounded loopback dial of the
// port whisper-server was told to bind. It is a connect probe rather than an HTTP one
// because whisper.cpp's server publishes no readiness endpoint to call - it loads the
// model and only then listens, so "accepting connections on the port we assigned it"
// is the strongest signal available without inventing a contract the binary does not
// have. What it does NOT prove is which model was loaded; that is why the model name
// is attested by the daemon (see whisper_attest.go) rather than inferred from here.
func probeWhisperUpstream(ctx context.Context, port int) error {
	dialCtx, cancel := context.WithTimeout(ctx, whisperSidecarHealthTimeout)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(dialCtx, "tcp", net.JoinHostPort(llm.SidecarHost, strconv.Itoa(port)))
	if err != nil {
		return err
	}
	return conn.Close()
}

// setWhisperSidecarStatus records why an ENABLED sidecar is not running, for the
// readiness surface.
func (d *Daemon) setWhisperSidecarStatus(status string) {
	d.whisperSidecarStatus.Store(&status)
}

// WhisperSidecarState reports the whisper sidecar's state for status surfaces: the
// supervisor's own state once a process is being supervised, otherwise the recorded
// reason an enabled sidecar is down, otherwise "" (no whisper sidecar configured).
// Read concurrently with the supervisor goroutine's writes, so both fields are atomic.
func (d *Daemon) WhisperSidecarState() string {
	if sup := d.whisperSidecar.Load(); sup != nil {
		return sup.State().String()
	}
	if status := d.whisperSidecarStatus.Load(); status != nil {
		return *status
	}
	return ""
}
