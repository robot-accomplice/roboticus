package mediadevices

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

const (
	imageSnapBinary      = "imagesnap"
	imageSnapDeviceLine  = "=>"
	imageSnapVideoHeader = "Video Devices:"
)

type ImageSnapDiscoverer struct {
	ExecutablePath string
}

func (d ImageSnapDiscoverer) ListDevices(ctx context.Context, opts Options) ([]Device, error) {
	exe, err := resolveImageSnapExecutable(firstNonEmpty(opts.ImageSnapPath, d.ExecutablePath))
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, exe, "-l")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("list imagesnap devices: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return parseImageSnapDevices(string(output), opts), nil
}

func parseImageSnapDevices(output string, opts Options) []Device {
	inDevices := false
	var devices []Device
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == imageSnapVideoHeader {
			inDevices = true
			continue
		}
		if !inDevices || !strings.HasPrefix(trimmed, imageSnapDeviceLine) {
			continue
		}
		name := strings.TrimSpace(strings.TrimPrefix(trimmed, imageSnapDeviceLine))
		if name == "" {
			continue
		}
		devices = append(devices, Device{
			Kind:     KindVideoInput,
			Provider: ProviderImageSnap,
			ID:       name,
			Name:     name,
			State:    StateAvailable,
			Selected: opts.PreferredCamera != "" && opts.PreferredCamera == name,
		})
	}
	return devices
}

func resolveImageSnapExecutable(configured string) (string, error) {
	if strings.TrimSpace(configured) != "" {
		if _, err := os.Stat(configured); err != nil {
			return "", fmt.Errorf("configured imagesnap executable %q unavailable: %w", configured, err)
		}
		return configured, nil
	}
	path, err := exec.LookPath(imageSnapBinary)
	if err != nil {
		return "", fmt.Errorf("imagesnap executable not found on PATH")
	}
	return path, nil
}
