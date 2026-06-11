package mediadevices

import (
	"context"
	"runtime"
	"strings"
)

type Service struct {
	discoverers []Discoverer
}

func NewService(discoverers ...Discoverer) *Service {
	return &Service{discoverers: discoverers}
}

func DefaultService(opts Options) *Service {
	var discoverers []Discoverer
	if strings.TrimSpace(opts.Provider) == "" || strings.EqualFold(opts.Provider, ProviderFFmpegAVFoundation) {
		discoverers = append(discoverers, AVFoundationDiscoverer{ExecutablePath: opts.FFmpegPath})
	}
	if runtime.GOOS == "darwin" && (strings.TrimSpace(opts.Provider) == "" || strings.EqualFold(opts.Provider, ProviderImageSnap)) {
		discoverers = append(discoverers, ImageSnapDiscoverer{ExecutablePath: opts.ImageSnapPath})
	}
	if runtime.GOOS == "darwin" {
		discoverers = append(discoverers, MacOSAudioDiscoverer{})
	}
	return NewService(discoverers...)
}

func (s *Service) List(ctx context.Context, opts Options) (Inventory, error) {
	var inventory Inventory
	for _, discoverer := range s.discoverers {
		devices, err := discoverer.ListDevices(ctx, opts)
		if err != nil {
			return inventory, err
		}
		inventory.Devices = append(inventory.Devices, devices...)
	}
	return inventory, nil
}

func FilterByKind(devices []Device, kinds ...string) []Device {
	allowed := map[string]bool{}
	for _, kind := range kinds {
		allowed[kind] = true
	}
	var filtered []Device
	for _, device := range devices {
		if allowed[device.Kind] {
			filtered = append(filtered, device)
		}
	}
	return filtered
}
