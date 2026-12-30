package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

const (
	cameraStreamBoundary = "koposframe"
	cameraStreamInterval = 100 * time.Millisecond // ~10 FPS ceiling matching LiveStream
)

// CameraStreamHandler streams the daemon's active low-resolution camera frames
// as MJPEG (multipart/x-mixed-replace) for live dashboard viewing and client-side
// object recognition, or a single JPEG when ?snapshot=1 is requested.
func CameraStreamHandler(latestFrame func() ([]byte, bool)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if latestFrame == nil {
			writeCameraStreamUnavailable(w, "camera live stream is unavailable")
			return
		}
		if r.URL.Query().Get("snapshot") == "1" {
			frame, ok := latestFrame()
			if !ok || len(frame) == 0 {
				writeCameraStreamUnavailable(w, "camera stream is not active; enable camera and listen mode")
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Cache-Control", "no-store, max-age=0")
			_, _ = w.Write(frame)
			return
		}

		frame, ok := latestFrame()
		if !ok || len(frame) == 0 {
			writeCameraStreamUnavailable(w, "camera stream is not active; enable camera and listen mode")
			return
		}

		w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary="+cameraStreamBoundary)
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
		w.Header().Set("Connection", "keep-alive")
		flusher, _ := w.(http.Flusher)

		writePart := func(data []byte) bool {
			header := fmt.Sprintf("--%s\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", cameraStreamBoundary, len(data))
			if _, err := w.Write([]byte(header)); err != nil {
				return false
			}
			if _, err := w.Write(data); err != nil {
				return false
			}
			if _, err := w.Write([]byte("\r\n")); err != nil {
				return false
			}
			if flusher != nil {
				flusher.Flush()
			}
			return true
		}

		if !writePart(frame) {
			return
		}
		last := frame
		ticker := time.NewTicker(cameraStreamInterval)
		defer ticker.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-ticker.C:
				next, ok := latestFrame()
				if !ok || len(next) == 0 {
					continue
				}
				if bytes.Equal(next, last) {
					continue
				}
				if !writePart(next) {
					return
				}
				last = next
			}
		}
	}
}

func writeCameraStreamUnavailable(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
