package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCameraStreamHandler_SnapshotAndUnavailable(t *testing.T) {
	hNil := CameraStreamHandler(nil)
	rr := httptest.NewRecorder()
	hNil.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/camera/stream?snapshot=1", nil))
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil provider status = %d, want 503", rr.Code)
	}

	fakeJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 0xFF, 0xD9}
	hLive := CameraStreamHandler(func() ([]byte, bool) { return fakeJPEG, true })
	rr2 := httptest.NewRecorder()
	hLive.ServeHTTP(rr2, httptest.NewRequest(http.MethodGet, "/camera/stream?snapshot=1", nil))
	if rr2.Code != http.StatusOK {
		t.Fatalf("snapshot status = %d, want 200", rr2.Code)
	}
	if ct := rr2.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("Content-Type = %q, want image/jpeg", ct)
	}
	if rr2.Body.Len() != len(fakeJPEG) {
		t.Fatalf("snapshot len = %d, want %d", rr2.Body.Len(), len(fakeJPEG))
	}
}

func TestCameraStreamHandler_StreamsMultipartMJPEG(t *testing.T) {
	fakeJPEG := []byte{0xFF, 0xD8, 0xAA, 0xBB, 0xFF, 0xD9}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/camera/stream", nil).WithContext(ctx)
	rr := httptest.NewRecorder()
	CameraStreamHandler(func() ([]byte, bool) { return fakeJPEG, true }).ServeHTTP(rr, req)

	if ct := rr.Header().Get("Content-Type"); !strings.Contains(ct, "multipart/x-mixed-replace") {
		t.Fatalf("Content-Type = %q, want multipart/x-mixed-replace", ct)
	}
	if !strings.Contains(rr.Body.String(), "--"+cameraStreamBoundary) {
		t.Fatalf("expected MJPEG boundary %q in response body", cameraStreamBoundary)
	}
}
