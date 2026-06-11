package mediadevices

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

const (
	ffmpegBinary         = "ffmpeg"
	avfVideoHeader       = "AVFoundation video devices:"
	avfAudioHeader       = "AVFoundation audio devices:"
	avfInputProbeTimeout = "Error opening input"
)

var avfDeviceLine = regexp.MustCompile(`\[(\d+)\]\s+(.+)$`)

type AVFoundationDiscoverer struct {
	ExecutablePath string
}

func (d AVFoundationDiscoverer) ListDevices(ctx context.Context, opts Options) ([]Device, error) {
	exe, err := resolveFFmpegExecutable(firstNonEmpty(opts.FFmpegPath, d.ExecutablePath))
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, exe, "-hide_banner", "-f", "avfoundation", "-list_devices", "true", "-i", "")
	output, err := cmd.CombinedOutput()
	text := string(output)
	if err != nil && !strings.Contains(text, avfInputProbeTimeout) {
		return nil, fmt.Errorf("list avfoundation devices: %w: %s", err, strings.TrimSpace(text))
	}
	return parseAVFoundationDevices(text, opts), nil
}

func parseAVFoundationDevices(output string, opts Options) []Device {
	section := ""
	var devices []Device
	for _, line := range strings.Split(output, "\n") {
		switch {
		case strings.Contains(line, avfVideoHeader):
			section = "video"
			continue
		case strings.Contains(line, avfAudioHeader):
			section = "audio"
			continue
		}
		match := avfDeviceLine.FindStringSubmatch(line)
		if len(match) != 3 || section == "" {
			continue
		}
		index := match[1]
		name := strings.TrimSpace(match[2])
		switch section {
		case "video":
			id := index + ":none"
			kind := KindVideoInput
			if strings.HasPrefix(strings.ToLower(name), "capture screen") {
				kind = KindScreenInput
			}
			devices = append(devices, Device{
				Kind:     kind,
				Provider: ProviderFFmpegAVFoundation,
				ID:       id,
				Name:     name,
				State:    StateAvailable,
				Selected: opts.PreferredCamera != "" && opts.PreferredCamera == id,
			})
		case "audio":
			id := "none:" + index
			devices = append(devices, Device{
				Kind:     KindAudioInput,
				Provider: ProviderFFmpegAVFoundation,
				ID:       id,
				Name:     name,
				State:    StateAvailable,
				Selected: opts.PreferredAudioInput != "" && opts.PreferredAudioInput == id,
			})
		}
	}
	return devices
}

func resolveFFmpegExecutable(configured string) (string, error) {
	if strings.TrimSpace(configured) != "" {
		if _, err := os.Stat(configured); err != nil {
			return "", fmt.Errorf("configured ffmpeg executable %q unavailable: %w", configured, err)
		}
		return configured, nil
	}
	path, err := exec.LookPath(ffmpegBinary)
	if err != nil {
		return "", fmt.Errorf("ffmpeg executable not found on PATH")
	}
	return path, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
