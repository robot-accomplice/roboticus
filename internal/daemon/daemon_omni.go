package daemon

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/omni"
	"roboticus/internal/pipeline"
)

func (d *Daemon) ensureOmniReady(ctx context.Context, cfg *core.Config) (*omni.Client, string, error) {
	if cfg == nil || !cfg.Listen.Omni.Enabled {
		return nil, "", fmt.Errorf("listen.omni is not enabled")
	}
	ocfg := cfg.Listen.Omni
	d.omniMu.Lock()
	defer d.omniMu.Unlock()

	timeout := time.Duration(ocfg.RequestTimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	if d.omniClient == nil || d.omniClient.BaseURL != ocfg.EffectiveServerURL() {
		d.omniClient = &omni.Client{
			BaseURL: ocfg.EffectiveServerURL(),
			Timeout: timeout,
		}
		d.omniInited = false
	}

	if err := d.omniClient.Health(ctx); err != nil {
		if !ocfg.AutoStart {
			return nil, "", fmt.Errorf("omni sidecar at %s unreachable: %w", ocfg.EffectiveServerURL(), err)
		}
		if d.omniSidecar == nil {
			d.omniSidecar = omni.NewSidecar(ocfg)
		}
		if startErr := d.omniSidecar.Start(ctx); startErr != nil {
			return nil, "", startErr
		}
	}

	if !d.omniInited {
		outDir := filepath.Join(os.TempDir(), "roboticus-omni-out")
		if err := os.MkdirAll(outDir, 0o700); err != nil {
			return nil, "", fmt.Errorf("create omni output dir: %w", err)
		}
		visionBackend := strings.TrimSpace(ocfg.VisionBackend)
		if visionBackend == "" {
			visionBackend = "metal"
		}
		t2wDev := strings.TrimSpace(ocfg.Token2WavDevice)
		if t2wDev == "" {
			t2wDev = "gpu:0"
		}
		ttsLayers := ocfg.TTSGPULayers
		if ttsLayers <= 0 {
			ttsLayers = 100
		}
		mediaType := 1 // audio-only
		if cfg.Camera.Enabled {
			mediaType = 2 // audio + video
		}
		if err := d.omniClient.Init(ctx, omni.InitRequest{
			MediaType:       mediaType,
			UseTTS:          ocfg.EffectiveUseTTS(),
			DuplexMode:      ocfg.EffectiveDuplexMode(),
			FCMode:          false,
			TTSGPULayers:    ttsLayers,
			Token2WavDevice: t2wDev,
			VisionBackend:   visionBackend,
			OutputDir:       outDir,
		}); err != nil {
			return nil, "", fmt.Errorf("omni_init: %w", err)
		}
		d.omniOutputDir = outDir
		d.omniInited = true
		d.omniCnt = 0
		log.Info().Str("url", ocfg.EffectiveServerURL()).Int("media_type", mediaType).Msg("duplex omni session initialized")
	}
	return d.omniClient, d.omniOutputDir, nil
}

// dispatchOmniListenTurn routes a live listen utterance + latest camera frame through
// llama-omni-server (/v1/stream/prefill -> /v1/stream/decode) for low-latency duplex response.
func (d *Daemon) dispatchOmniListenTurn(ctx context.Context, cfg *core.Config, input pipeline.Input) error {
	client, outDir, err := d.ensureOmniReady(ctx, cfg)
	if err != nil {
		return err
	}
	d.omniMu.Lock()
	d.omniCnt++
	cnt := d.omniCnt
	d.omniMu.Unlock()

	turnDir := filepath.Join(outDir, fmt.Sprintf("turn-%d", cnt))
	if err := os.MkdirAll(turnDir, 0o700); err != nil {
		return err
	}
	audioPath := filepath.Join(turnDir, "utterance.wav")
	if err := writeSilentWAV(audioPath, 16000, 1600); err != nil {
		return err
	}
	imgPath := ""
	if cfg.Camera.Enabled {
		if frame, ok := d.LatestCameraFrameJPEG(); ok && len(frame) > 0 {
			imgPath = filepath.Join(turnDir, "frame.jpg")
			_ = os.WriteFile(imgPath, frame, 0o600)
		}
	}

	d.publishPresenceState("thinking", "")
	if err := client.Prefill(ctx, omni.PrefillRequest{
		AudioPathPrefix: audioPath,
		ImgPathPrefix:   imgPath,
		Text:            input.Content,
		Cnt:             cnt,
	}); err != nil {
		d.publishPresenceState("listening", "")
		return fmt.Errorf("omni prefill: %w", err)
	}

	reply, isListen, err := client.DecodeStream(ctx, omni.DecodeRequest{
		DebugDir: turnDir,
		RoundIdx: cnt,
	}, nil)
	if err != nil {
		d.publishPresenceState("listening", "")
		return fmt.Errorf("omni decode: %w", err)
	}
	reply = strings.TrimSpace(reply)
	if reply != "" && !isListen {
		d.speakListenReply(ctx, reply)
	} else {
		d.publishPresenceState("listening", "")
	}
	return nil
}

func (d *Daemon) stopOmniSidecar() {
	if d == nil {
		return
	}
	d.omniMu.Lock()
	sidecar := d.omniSidecar
	d.omniSidecar = nil
	d.omniInited = false
	d.omniMu.Unlock()
	if sidecar != nil {
		sidecar.Stop()
	}
}

// writeSilentWAV writes a minimal valid 16-bit mono PCM WAV file so text+image
// prefill turns satisfy llama-omni-server's required audio_path_prefix parameter.
func writeSilentWAV(path string, sampleRate, samples int) error {
	dataBytes := samples * 2
	buf := make([]byte, 44+dataBytes)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataBytes))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[22:24], 1)
	binary.LittleEndian.PutUint32(buf[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(buf[28:32], uint32(sampleRate*2))
	binary.LittleEndian.PutUint16(buf[32:34], 2)
	binary.LittleEndian.PutUint16(buf[34:36], 16)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataBytes))
	return os.WriteFile(path, buf, 0o600)
}
