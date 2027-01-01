package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/camera"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

const macOSEyesHelperSwift = `import Cocoa
import WebKit

class EyesDelegate: NSObject, NSApplicationDelegate, WKUIDelegate {
    var window: NSWindow!
    let targetURL: URL
    let width: CGFloat
    let height: CGFloat

    init(url: URL, width: CGFloat, height: CGFloat) {
        self.targetURL = url
        self.width = width
        self.height = height
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        let rect = NSRect(x: 0, y: 0, width: width, height: height)
        let style: NSWindow.StyleMask = [.titled, .closable, .resizable, .fullSizeContentView]
        window = NSWindow(contentRect: rect, styleMask: style, backing: .buffered, defer: false)
        window.title = "Roboticus Eyes"
        window.titleVisibility = .hidden
        window.titlebarAppearsTransparent = true
        window.isMovableByWindowBackground = true
        window.backgroundColor = NSColor(red: 0.02, green: 0.027, blue: 0.043, alpha: 1.0)
        window.minSize = NSSize(width: 220, height: 140)
        window.level = .floating
        window.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]

        let webView = WKWebView(frame: rect)
        webView.uiDelegate = self
        webView.setValue(false, forKey: "drawsBackground")
        webView.autoresizingMask = [.width, .height]
        webView.load(URLRequest(url: targetURL))
        window.contentView = webView

        if let screen = NSScreen.main {
            let vf = screen.visibleFrame
            let x = vf.maxX - width - 24
            let y = vf.maxY - height - 24
            window.setFrameOrigin(NSPoint(x: x, y: y))
        } else {
            window.center()
        }
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    func webView(_ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration, for navigationAction: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
        if let url = navigationAction.request.url {
            NSWorkspace.shared.open(url)
        }
        return nil
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        return true
    }
}

let args = CommandLine.arguments
let urlStr = args.count > 1 ? args[1] : "http://127.0.0.1:18789/eyes"
let w = args.count > 2 ? CGFloat(Double(args[2]) ?? 300) : 300
let h = args.count > 3 ? CGFloat(Double(args[3]) ?? 200) : 200
guard let url = URL(string: urlStr) else { exit(1) }

let app = NSApplication.shared
app.setActivationPolicy(.accessory)
let delegate = EyesDelegate(url: url, width: w, height: h)
app.delegate = delegate
app.run()
`

// launchEyesWindow opens the standalone /eyes procedural window when listen mode
// activates. It runs at most once per listen activation and is skipped in tests.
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

	if err := d.openEyesWindow(cfg); err != nil {
		log.Warn().Err(err).Msg("eyes window: auto-launch failed")
	}
}

// RelaunchEyesWindow opens (or re-opens) the standalone always-on-top /eyes
// window on demand, such as from the dashboard's 1-click relaunch button.
func (d *Daemon) RelaunchEyesWindow() error {
	if d == nil {
		return fmt.Errorf("daemon is nil")
	}
	cfg := d.currentConfig()
	if cfg == nil {
		return fmt.Errorf("config unavailable")
	}
	d.listenMu.Lock()
	d.eyesWindowLaunched = true
	d.listenMu.Unlock()
	return d.openEyesWindow(cfg)
}

func (d *Daemon) openEyesWindow(cfg *core.Config) error {
	bind := strings.TrimSpace(cfg.Server.Bind)
	if bind == "" || bind == "0.0.0.0" || bind == "::" {
		bind = "127.0.0.1"
	}
	port := cfg.Server.Port
	if port <= 0 {
		port = 18789
	}
	eyesURL := fmt.Sprintf("http://%s:%d/eyes", bind, port)

	instanceDir := core.InstanceDir(cfg)
	cmd := buildEyesWindowCommand(runtime.GOOS, eyesURL, instanceDir)
	if cmd == nil {
		return fmt.Errorf("eyes window launcher unavailable on %s", runtime.GOOS)
	}

	// Replace any previous daemon-owned floating helper so relaunches do not stack duplicates.
	d.listenMu.Lock()
	prev := d.eyesWindowCmd
	d.eyesWindowCmd = nil
	d.listenMu.Unlock()
	if prev != nil && prev.Process != nil {
		_ = prev.Process.Kill()
	}

	if err := cmd.Start(); err != nil {
		return err
	}
	d.listenMu.Lock()
	d.eyesWindowCmd = cmd
	d.listenMu.Unlock()
	go func() {
		_ = cmd.Wait()
		d.listenMu.Lock()
		if d.eyesWindowCmd == cmd {
			d.eyesWindowCmd = nil
		}
		d.listenMu.Unlock()
	}()
	log.Info().Str("url", eyesURL).Str("launcher", filepath.Base(cmd.Path)).Msg("eyes window launched")
	return nil
}

func ensureMacOSEyesHelper(instanceDir string) (string, error) {
	swiftc, err := exec.LookPath("swiftc")
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(macOSEyesHelperSwift))
	tag := hex.EncodeToString(sum[:6])
	binDir := filepath.Join(instanceDir, "bin")
	if strings.TrimSpace(instanceDir) == "" {
		binDir = os.TempDir()
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return "", err
	}
	binPath := filepath.Join(binDir, "roboticus-eyes-"+tag)
	if st, err := os.Stat(binPath); err == nil && !st.IsDir() && st.Size() > 0 {
		return binPath, nil
	}
	srcPath := filepath.Join(binDir, "roboticus-eyes-"+tag+".swift")
	if err := os.WriteFile(srcPath, []byte(macOSEyesHelperSwift), 0o600); err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(srcPath) }()
	tmpBin := binPath + ".tmp"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, swiftc, "-O", "-o", tmpBin, srcPath).CombinedOutput()
	if err != nil {
		_ = os.Remove(tmpBin)
		return "", fmt.Errorf("compile roboticus-eyes helper: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if err := os.Chmod(tmpBin, 0o755); err != nil {
		_ = os.Remove(tmpBin)
		return "", err
	}
	if err := os.Rename(tmpBin, binPath); err != nil {
		_ = os.Remove(tmpBin)
		return "", err
	}
	return binPath, nil
}

func buildEyesWindowCommand(goos, eyesURL, instanceDir string) *exec.Cmd {
	switch goos {
	case "darwin":
		if helper, err := ensureMacOSEyesHelper(instanceDir); err == nil && helper != "" {
			return exec.Command(helper, eyesURL, "300", "200")
		}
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
					"--window-size=300,200",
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
				return exec.Command(bin, "--app="+eyesURL, "--window-size=300,200")
			}
		}
		return exec.Command("cmd", "/c", "start", "", eyesURL)
	default:
		for _, bin := range []string{"google-chrome", "chromium", "chromium-browser"} {
			if path, err := exec.LookPath(bin); err == nil {
				return exec.Command(path, "--app="+eyesURL, "--window-size=300,200")
			}
		}
		return exec.Command("xdg-open", eyesURL)
	}
}

// startCameraGazeLoop keeps one persistent low-resolution camera stream open while
// listen.enabled and camera.enabled are active. Each frame runs through the fast
// local FaceMotionTracker (~1-2ms, $0) to stream smooth real-time presence.gaze at
// ~6 FPS, while the latest hot frame stays cached in memory for instant listen-turn
// vision and periodic local multimodal expression/subject updates.
func (d *Daemon) startCameraGazeLoop(ctx context.Context, cfg core.Config) {
	if d == nil || !cfg.Camera.Enabled || d.eventBus == nil || d.listenProviderOverride != nil {
		return
	}
	tracker := camera.NewFaceMotionTracker()
	stream := camera.NewLiveStream(camera.LiveStreamConfig{
		FFmpegPath: cfg.Camera.FFmpegPath,
		DeviceID:   cfg.Camera.DefaultDeviceID,
	}, func(frame *camera.Frame) {
		if frame == nil || len(frame.Data) == 0 {
			return
		}
		tr := tracker.Track(frame.Data)
		if tr.Detected && tr.Changed {
			d.eventBus.PublishEvent("presence.gaze", map[string]any{
				"gaze_x": tr.GazeX,
				"gaze_y": tr.GazeY,
			})
		}
	})

	d.listenMu.Lock()
	d.cameraStream = stream
	d.listenMu.Unlock()

	d.startFaceRecognitionLoop(ctx, cfg, stream)

	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer func() {
			d.listenMu.Lock()
			if d.cameraStream == stream {
				d.cameraStream = nil
			}
			d.listenMu.Unlock()
		}()
		if err := stream.Run(ctx); err != nil && ctx.Err() == nil {
			log.Warn().Err(err).Msg("camera live stream stopped")
		}
	}()

	if d.llm == nil {
		return
	}
	// When the local YuNet+SFace sidecar is provisioned, it already tracks face
	// gaze and identity at 2 FPS with zero LLM calls; skip the periodic background
	// multimodal LLM gaze poll so llama-server's KV cache stays hot for interactive turns.
	if _, _, _, faceIDReady := (&camera.FaceIDSidecar{InstanceDir: core.InstanceDir(&cfg)}).Provisioned(); faceIDReady {
		return
	}
	eval := &camera.LLMFrameEvaluator{
		Completer: d.llm,
		Model:     cfg.Models.Primary,
	}
	intervalSec := cfg.Camera.WatchIntervalSeconds
	if intervalSec < 60 {
		intervalSec = 60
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
				frame, ok := stream.LatestFrame()
				if !ok || frame == nil {
					continue
				}
				res := camera.CaptureResultFromFrame(*frame, "listen", "eyes_gaze", llm.ConsentGranted, llm.RetentionEphemeral)
				evalCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
				obs, err := eval.EvaluateGaze(evalCtx, res)
				cancel()
				if err != nil {
					log.Debug().Err(err).Msg("camera scene evaluation yielded or failed")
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

// latestCameraCaptureResult returns the latest hot frame from the active LiveStream
// as a canonical CaptureResult in <1ms without spawning a cold ffmpeg capture.
func (d *Daemon) latestCameraCaptureResult(channel, purpose string) *camera.CaptureResult {
	if d == nil {
		return nil
	}
	d.listenMu.Lock()
	stream := d.cameraStream
	d.listenMu.Unlock()
	if stream == nil {
		return nil
	}
	frame, ok := stream.LatestFrame()
	if !ok || frame == nil {
		return nil
	}
	return camera.CaptureResultFromFrame(*frame, channel, purpose, llm.ConsentGranted, llm.RetentionEphemeral)
}

// LatestCameraFrameJPEG returns the raw JPEG bytes of the latest frame from the
// active LiveStream for live dashboard MJPEG viewing (/camera/stream).
func (d *Daemon) LatestCameraFrameJPEG() ([]byte, bool) {
	if d == nil {
		return nil, false
	}
	d.listenMu.Lock()
	stream := d.cameraStream
	d.listenMu.Unlock()
	if stream == nil {
		return nil, false
	}
	frame, ok := stream.LatestFrame()
	if !ok || frame == nil || len(frame.Data) == 0 {
		return nil, false
	}
	return frame.Data, true
}
