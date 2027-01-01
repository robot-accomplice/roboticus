package camera

import (
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func TestImageSnapProvider_Capture(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture uses POSIX sh")
	}
	dir := t.TempDir()
	fixture := filepath.Join(dir, "fixture.jpg")
	writeTestJPEG(t, fixture)
	script := filepath.Join(dir, "imagesnap")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nfor last do :; done\ncp '"+fixture+"' \"$last\"\n"), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	provider, err := NewImageSnapProvider(ImageSnapConfig{ExecutablePath: script})
	if err != nil {
		t.Fatalf("NewImageSnapProvider: %v", err)
	}
	frame, err := provider.Capture(context.Background(), CaptureRequest{
		DeviceID:  "MacBook Air Camera",
		Consent:   llm.ConsentGranted,
		Retention: llm.RetentionEphemeral,
	})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if frame.Provider != ProviderImageSnap || frame.DeviceID != "MacBook Air Camera" {
		t.Fatalf("frame provider/device = %s/%s", frame.Provider, frame.DeviceID)
	}
	if frame.Width != 2 || frame.Height != 1 || len(frame.Data) == 0 {
		t.Fatalf("frame dimensions/data = %dx%d %d bytes", frame.Width, frame.Height, len(frame.Data))
	}
}

func TestImageSnapProvider_PermissionDenied(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture uses POSIX sh")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "imagesnap")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho 'Error: Camera access not granted.'\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	provider, err := NewImageSnapProvider(ImageSnapConfig{ExecutablePath: script})
	if err != nil {
		t.Fatalf("NewImageSnapProvider: %v", err)
	}
	_, err = provider.Capture(context.Background(), CaptureRequest{Consent: llm.ConsentGranted})
	if err == nil {
		t.Fatal("Capture error = nil, want permission failure")
	}
	got := err.Error()
	for _, want := range []string{
		"imagesnap camera permission denied",
		"macOS grants Camera permission to the launching application",
		"terminal, IDE, or agent app that started Roboticus",
		script,
		"default",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("error %q missing %q", got, want)
		}
	}
}

func writeTestJPEG(t *testing.T, path string) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 1))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	img.Set(1, 0, color.RGBA{B: 255, A: 255})
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("create fixture: %v", err)
	}
	defer func() { _ = file.Close() }()
	if err := jpeg.Encode(file, img, nil); err != nil {
		t.Fatalf("encode fixture: %v", err)
	}
}
