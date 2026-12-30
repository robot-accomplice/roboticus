package daemon

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/camera"
	"kopos/internal/core"
	"kopos/internal/llm"
)

// launchEyesWindow opens the standalone /eyes procedural window in an independent
// chromeless browser app window when listen mode activates. It runs at most once
// per listen activation and is skipped in tests (when listenProviderOverride is set).
func (d *Daemon) launchEyesWindow(cfg *core.Config) {
	if d == nil || cfg == nil || d.listenProviderOverride != nil {
		return
	}
	d.listenMu.Lock()
	if d.eyesWindowLaunched {
		d.listenMu.Unlock()
		return
	}
	d.eyesWindowLaunched = true
	d.listenMu.Unlock()

	bind := strings.TrimSpace(cfg.Server.Bind)
	if bind == "" || bind == "0.0.0.0" || bind == "::" {
		bind = "127.0.0.1"
	}
	port := cfg.Server.Port
	if port <= 0 {
		port = 18789
	}
	eyesURL := fmt.Sprintf("http://%s:%d/eyes", bind, port)

	cmd := buildEyesWindowCommand(runtime.GOOS, eyesURL)
	if cmd == nil {
		return
	}
	if err := cmd.Start(); err != nil {
		log.Warn().Err(err).Str("url", eyesURL).Msg("eyes window: auto-launch failed")
		return
	}
	go func() { _ = cmd.Wait() }()
	log.Info().Str("url", eyesURL).Msg("eyes window launched")
}

func buildEyesWindowCommand(goos, eyesURL string) *exec.Cmd {
	switch goos {
	case "darwin":
		chromeCandidates := []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
		}
		for _, bin := range chromeCandidates {
			if _, err := os.Stat(bin); err == nil {
				return exec.Command(bin,
					"--app="+eyesURL,
					"--window-size=440,280",
					"--new-window",
				)
			}
		}
		return exec.Command("open", eyesURL)
	case "windows":
		edgeCandidates := []string{
			`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
			`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		}
		for _, bin := range edgeCandidates {
			if _, err := os.Stat(bin); err == nil {
				return exec.Command(bin, "--app="+eyesURL, "--window-size=440,280")
			}
		}
		return exec.Command("cmd", "/c", "start", "", eyesURL)
	default:
		for _, bin := range []string{"google-chrome", "chromium", "chromium-browser"} {
			if path, err := exec.LookPath(bin); err == nil {
				return exec.Command(path, "--app="+eyesURL, "--window-size=440,280")
			}
		}
		return exec.Command("xdg-open", eyesURL)
	}
}

// startCameraGazeLoop periodically captures a consented local camera frame while
// both listen.enabled and camera.enabled are active, evaluates where the agent
// should look and what expression fits the scene using the local multimodal model
// (NoReasoning=true, NoEscalate=true, $0), and publishes presence.gaze on EventBus.
func (d *Daemon) startCameraGazeLoop(ctx context.Context, cfg core.Config) {
	if d == nil || !cfg.Camera.Enabled || d.llm == nil || d.eventBus == nil || d.listenProviderOverride != nil {
		return
	}
	camSvc := buildCameraService(cfg.Camera)
	if camSvc == nil {
		log.Debug().Msg("camera gaze loop skipped: camera service unavailable")
		return
	}
	eval := &camera.LLMFrameEvaluator{
		Completer: d.llm,
		Model:     cfg.Models.Primary,
	}
	intervalSec := cfg.Camera.WatchIntervalSeconds
	if intervalSec < 12 {
		intervalSec = 12
	}
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		ticker := time.NewTicker(time.Duration(intervalSec) * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				capCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
				res, err := camSvc.Capture(capCtx, camera.CaptureRequest{
					Channel:   "listen",
					Purpose:   "eyes_gaze",
					Consent:   "operator_enabled",
					Retention: llm.RetentionEphemeral,
				})
				if err != nil {
					cancel()
					log.Debug().Err(err).Msg("camera gaze capture skipped")
					continue
				}
				obs, err := eval.EvaluateGaze(capCtx, res)
				cancel()
				if err != nil {
					log.Debug().Err(err).Msg("camera gaze evaluation yielded or failed")
					continue
				}
				d.eventBus.PublishEvent("presence.gaze", map[string]any{
					"gaze_x":     obs.GazeX,
					"gaze_y":     obs.GazeY,
					"expression": obs.Expression,
					"subject":    obs.Subject,
				})
			}
		}
	}()
}
