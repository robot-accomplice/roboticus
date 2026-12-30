package camera

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/rs/zerolog/log"
)

const (
	// DefaultFaceIDPort is the loopback port for the local YuNet + SFace sidecar.
	DefaultFaceIDPort = 11439
	yunetModelFile    = "face_detection_yunet_2023mar.onnx"
	sfaceModelFile    = "face_recognition_sface_2021dec.onnx"
)

const faceIDServerPy = `import json, sys, os
from http.server import BaseHTTPRequestHandler, HTTPServer
import numpy as np
import cv2

port = int(sys.argv[1])
yunet_path = sys.argv[2]
sface_path = sys.argv[3]

detector = cv2.FaceDetectorYN.create(yunet_path, "", (320, 320), 0.72, 0.3, 10)
recognizer = cv2.FaceRecognizerSF.create(sface_path, "")

class Handler(BaseHTTPRequestHandler):
    def log_message(self, format, *args):
        return
    def do_GET(self):
        if self.path == "/health":
            body = b'{"status":"ok"}'
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        self.send_response(404)
        self.end_headers()
    def do_POST(self):
        if self.path != "/detect":
            self.send_response(404)
            self.end_headers()
            return
        length = int(self.headers.get("Content-Length", "0"))
        raw = self.rfile.read(length) if length > 0 else b""
        arr = np.frombuffer(raw, dtype=np.uint8)
        img = cv2.imdecode(arr, cv2.IMREAD_COLOR)
        if img is None:
            self.send_response(400)
            self.end_headers()
            return
        h, w = img.shape[:2]
        detector.setInputSize((w, h))
        _, faces = detector.detect(img)
        results = []
        if faces is not None:
            for f in faces:
                x, y, fw, fh = float(f[0]), float(f[1]), float(f[2]), float(f[3])
                conf = float(f[-1])
                aligned = recognizer.alignCrop(img, f)
                feat = recognizer.feature(aligned).flatten().tolist()
                results.append({
                    "box": [max(0.0, x / w), max(0.0, y / h), min(1.0, fw / w), min(1.0, fh / h)],
                    "confidence": conf,
                    "embedding": feat,
                })
        body = json.dumps({"faces": results}).encode("utf-8")
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

HTTPServer(("127.0.0.1", port), Handler).serve_forever()
`

// FaceIDSidecar manages the optional local YuNet + SFace HTTP server when
// provisioned under <InstanceDir>/face-id/.
type FaceIDSidecar struct {
	InstanceDir string
	Port        int
}

// BaseURL returns the loopback HTTP base URL of the sidecar.
func (s *FaceIDSidecar) BaseURL() string {
	port := s.Port
	if port <= 0 {
		port = DefaultFaceIDPort
	}
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

// Provisioned reports whether the local venv and both ONNX models exist on disk.
func (s *FaceIDSidecar) Provisioned() (pythonBin, yunetPath, sfacePath string, ok bool) {
	if s == nil || s.InstanceDir == "" {
		return "", "", "", false
	}
	base := filepath.Join(s.InstanceDir, "face-id")
	if runtime.GOOS == "windows" {
		pythonBin = filepath.Join(base, ".venv", "Scripts", "python.exe")
	} else {
		pythonBin = filepath.Join(base, ".venv", "bin", "python")
	}
	yunetPath = filepath.Join(base, "models", yunetModelFile)
	sfacePath = filepath.Join(base, "models", sfaceModelFile)
	for _, p := range []string{pythonBin, yunetPath, sfacePath} {
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			return "", "", "", false
		}
	}
	return pythonBin, yunetPath, sfacePath, true
}

// Run starts the local face-ID sidecar until ctx cancels. No-op if not provisioned.
func (s *FaceIDSidecar) Run(ctx context.Context) error {
	pythonBin, yunetPath, sfacePath, ok := s.Provisioned()
	if !ok {
		return nil
	}
	port := s.Port
	if port <= 0 {
		port = DefaultFaceIDPort
	}
	scriptPath := filepath.Join(s.InstanceDir, "face-id", "server.py")
	if err := os.WriteFile(scriptPath, []byte(faceIDServerPy), 0o600); err != nil {
		return err
	}
	for {
		if ctx.Err() != nil {
			return nil
		}
		cmd := exec.CommandContext(ctx, pythonBin, scriptPath, strconv.Itoa(port), yunetPath, sfacePath)
		if err := cmd.Start(); err != nil {
			return err
		}
		log.Info().Int("port", port).Msg("local YuNet+SFace face-ID sidecar started")
		err := cmd.Wait()
		if ctx.Err() != nil {
			return nil
		}
		log.Warn().Err(err).Msg("face-ID sidecar exited; restarting after backoff")
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(3 * time.Second):
		}
	}
}

// WaitHealthy polls GET /health until ready or timeout.
func (s *FaceIDSidecar) WaitHealthy(ctx context.Context, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 500 * time.Millisecond}
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return false
		}
		resp, err := client.Get(s.BaseURL() + "/health")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return true
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	return false
}
