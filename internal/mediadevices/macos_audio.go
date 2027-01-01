package mediadevices

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"

	"roboticus/internal/core"
)

const systemProfilerBinary = "system_profiler"

type MacOSAudioDiscoverer struct{}

func (d MacOSAudioDiscoverer) ListDevices(ctx context.Context, opts Options) ([]Device, error) {
	cmd := exec.CommandContext(ctx, core.ResolveSystemBinary(systemProfilerBinary), "SPAudioDataType", "-json")
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("list macOS audio devices: %w", err)
	}
	return parseMacOSAudioDevices(output, opts)
}

type systemProfilerAudio struct {
	SPAudioDataType []struct {
		Items []systemProfilerAudioItem `json:"_items"`
	} `json:"SPAudioDataType"`
}

type systemProfilerAudioItem struct {
	Name                  string `json:"_name"`
	OutputChannels        int    `json:"coreaudio_device_output"`
	DefaultOutputDevice   string `json:"coreaudio_default_audio_output_device"`
	DefaultSystemDevice   string `json:"coreaudio_default_audio_system_device"`
	OutputSource          string `json:"coreaudio_output_source"`
	DeviceTransport       string `json:"coreaudio_device_transport"`
	DeviceManufacturer    string `json:"coreaudio_device_manufacturer"`
	DefaultLocalizedValue string `json:"_properties"`
}

func parseMacOSAudioDevices(output []byte, opts Options) ([]Device, error) {
	var payload systemProfilerAudio
	if err := json.Unmarshal(output, &payload); err != nil {
		return nil, fmt.Errorf("parse macOS audio devices: %w", err)
	}
	seen := map[string]bool{}
	var devices []Device
	for _, section := range payload.SPAudioDataType {
		for _, item := range section.Items {
			if item.OutputChannels <= 0 || strings.TrimSpace(item.Name) == "" {
				continue
			}
			id := stableOutputID(item.Name)
			if seen[id] {
				continue
			}
			seen[id] = true
			selected := opts.PreferredAudioOutput == id
			if opts.PreferredAudioOutput == "" {
				selected = item.DefaultOutputDevice == "spaudio_yes" || item.DefaultSystemDevice == "spaudio_yes"
			}
			note := strings.TrimSpace(item.OutputSource)
			if note == "" {
				note = strings.TrimSpace(item.DeviceTransport)
			}
			devices = append(devices, Device{
				Kind:     KindAudioOutput,
				Provider: ProviderMacOSSystemAudio,
				ID:       id,
				Name:     item.Name,
				State:    StateAvailable,
				Selected: selected,
				Note:     note,
			})
		}
	}
	return devices, nil
}

func stableOutputID(name string) string {
	id := strings.ToLower(strings.TrimSpace(name))
	id = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r
		case r >= '0' && r <= '9':
			return r
		case r == '-' || r == '_':
			return r
		default:
			return '-'
		}
	}, id)
	for strings.Contains(id, "--") {
		id = strings.ReplaceAll(id, "--", "-")
	}
	return strings.Trim(id, "-")
}
