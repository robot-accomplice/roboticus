package camera

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/llm"
	"roboticus/internal/mediadevices"
)

const (
	defaultStreamFPS       = 8
	defaultStreamWidth     = 640
	streamMaxFrameBytes    = 2 << 20 // 2 MiB per low-res MJPEG frame
	streamRetryBackoff     = 3 * time.Second
	streamReadBufferBytes  = 64 * 1024
)

// LiveStreamConfig configures a persistent low-resolution camera frame stream.
type LiveStreamConfig struct {
	FFmpegPath string
	DeviceID   string
	FPS        int
	Width      int
}

// LiveStream keeps one persistent low-resolution ffmpeg MJPEG stream open so
// real-time local face tracking and instant listen-turn vision share one camera
// handle without 8-second cold spawns or device contention.
type LiveStream struct {
	cfg     LiveStreamConfig
	mu      sync.RWMutex
	latest  *Frame
	onFrame func(*Frame)
}

// NewLiveStream creates a LiveStream with defaults applied.
func NewLiveStream(cfg LiveStreamConfig, onFrame func(*Frame)) *LiveStream {
	if cfg.FPS <= 0 {
		cfg.FPS = defaultStreamFPS
	}
	if cfg.Width <= 0 {
		cfg.Width = defaultStreamWidth
	}
	return &LiveStream{cfg: cfg, onFrame: onFrame}
}

// LatestFrame returns a copy of the most recently captured frame and whether one exists.
func (s *LiveStream) LatestFrame() (*Frame, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.RLock()
	f := s.latest
	s.mu.RUnlock()
	if f == nil || len(f.Data) == 0 {
		return nil, false
	}
	cp := *f
	return &cp, true
}

// Run streams frames until ctx is cancelled, automatically retrying after transient exits.
func (s *LiveStream) Run(ctx context.Context) error {
	if s == nil {
		return fmt.Errorf("camera live stream is nil")
	}
	exe, err := mediadevices.ResolveFFmpeg(s.cfg.FFmpegPath)
	if err != nil {
		return classify(FailureUnavailable, err)
	}
	for {
		if ctx.Err() != nil {
			return nil
		}
		err := s.runOnce(ctx, exe)
		if ctx.Err() != nil {
			return nil
		}
		log.Warn().Err(err).Msg("camera live stream exited; retrying after backoff")
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(streamRetryBackoff):
		}
	}
}

func (s *LiveStream) runOnce(ctx context.Context, exe string) error {
	args := buildLiveStreamArgs(runtime.GOOS, s.cfg.DeviceID, s.cfg.FPS, s.cfg.Width)
	cmd := exec.CommandContext(ctx, exe, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("camera stream stdout pipe: %w", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("camera stream start: %w", err)
	}
	log.Info().Int("fps", s.cfg.FPS).Int("width", s.cfg.Width).Str("device", s.effectiveDevice(runtime.GOOS)).Msg("camera live stream started")

	readErr := scanJPEGStream(ctx, stdout, func(jpegBytes []byte) {
		w, h := decodeJPEGDimensions(jpegBytes)
		frame := &Frame{
			Data:        jpegBytes,
			ContentType: DefaultFrameMime,
			Width:       w,
			Height:      h,
			CapturedAt:  time.Now().UTC(),
			Source:      llm.SourceCamera,
			Provider:    ProviderFFmpegAVF,
			DeviceID:    s.effectiveDevice(runtime.GOOS),
		}
		s.mu.Lock()
		s.latest = frame
		s.mu.Unlock()
		if s.onFrame != nil {
			s.onFrame(frame)
		}
	})
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil
	}
	if readErr != nil {
		return fmt.Errorf("camera stream read: %w (stderr: %s)", readErr, strings.TrimSpace(stderr.String()))
	}
	if waitErr != nil {
		return fmt.Errorf("camera stream exited: %w (stderr: %s)", waitErr, strings.TrimSpace(stderr.String()))
	}
	return fmt.Errorf("camera stream ended unexpectedly")
}

func (s *LiveStream) effectiveDevice(goos string) string {
	dev := strings.TrimSpace(s.cfg.DeviceID)
	if dev != "" {
		return dev
	}
	switch goos {
	case "darwin":
		return ffmpegDefaultAVFDevice
	case "linux":
		return "/dev/video0"
	default:
		return "0"
	}
}

func buildLiveStreamArgs(goos, deviceID string, fps, width int) []string {
	dev := strings.TrimSpace(deviceID)
	vf := fmt.Sprintf("fps=%d,scale=%d:-2", fps, width)
	base := []string{"-hide_banner", "-loglevel", "error"}
	switch goos {
	case "darwin":
		if dev == "" {
			dev = ffmpegDefaultAVFDevice
		}
		base = append(base, "-f", ffmpegAVFoundationFormat, "-framerate", ffmpegDefaultFrameRate, "-video_size", "1280x720", "-pixel_format", ffmpegDefaultPixelFormat, "-i", dev)
	case "linux":
		if dev == "" {
			dev = "/dev/video0"
		}
		base = append(base, "-f", "v4l2", "-i", dev)
	case "windows":
		if dev == "" {
			dev = "video=Integrated Camera"
		} else if !strings.HasPrefix(strings.ToLower(dev), "video=") {
			dev = "video=" + dev
		}
		base = append(base, "-f", "dshow", "-i", dev)
	default:
		base = append(base, "-i", dev)
	}
	return append(base, "-vf", vf, "-f", "mjpeg", "-q:v", strconv.Itoa(6), "pipe:1")
}

// scanJPEGStream reads concatenated MJPEG frames from r by detecting JPEG
// SOI (0xFF 0xD8) and EOI (0xFF 0xD9) markers and emits each complete frame.
func scanJPEGStream(ctx context.Context, r io.Reader, emit func([]byte)) error {
	br := bufio.NewReaderSize(r, streamReadBufferBytes)
	var buf []byte
	inFrame := false
	var prev byte
	chunk := make([]byte, 16*1024)
	for {
		if ctx.Err() != nil {
			return nil
		}
		n, err := br.Read(chunk)
		for i := 0; i < n; i++ {
			b := chunk[i]
			if !inFrame {
				if prev == 0xFF && b == 0xD8 {
					inFrame = true
					buf = append(buf[:0], 0xFF, 0xD8)
				}
				prev = b
				continue
			}
			buf = append(buf, b)
			if len(buf) > streamMaxFrameBytes {
				inFrame = false
				buf = buf[:0]
				prev = 0
				continue
			}
			if prev == 0xFF && b == 0xD9 {
				frameCopy := make([]byte, len(buf))
				copy(frameCopy, buf)
				emit(frameCopy)
				inFrame = false
				buf = buf[:0]
				prev = 0
				continue
			}
			prev = b
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

// CaptureResultFromFrame wraps a hot LiveStream Frame into a canonical CaptureResult
// so callers can invoke EmbeddedContentPart() identically to Service.Capture.
func CaptureResultFromFrame(frame Frame, channel, purpose, consent, retention string) *CaptureResult {
	req := CaptureRequest{
		DeviceID:  frame.DeviceID,
		Channel:   channel,
		Purpose:   purpose,
		Source:    firstNonEmpty(frame.Source, llm.SourceCamera),
		Consent:   normalizeConsent(consent),
		Retention: normalizeRetention(retention, llm.RetentionEphemeral),
	}
	return &CaptureResult{
		Frame:       frame,
		ContentPart: cameraContentPart(req, frame),
	}
}
