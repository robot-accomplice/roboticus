package media

import (
	"fmt"
	"strings"

	"roboticus/internal/mediadevices"
)

func printMediaDevices(devices []mediadevices.Device) {
	if len(devices) == 0 {
		fmt.Println("No media devices found.")
		return
	}
	kindWidth := maxMediaColumnWidth("KIND", devices, func(device mediadevices.Device) string { return device.Kind })
	providerWidth := maxMediaColumnWidth("PROVIDER", devices, func(device mediadevices.Device) string { return device.Provider })
	idWidth := maxMediaColumnWidth("ID", devices, func(device mediadevices.Device) string { return device.ID })
	stateWidth := maxMediaColumnWidth("STATE", devices, func(device mediadevices.Device) string { return device.State })
	format := fmt.Sprintf("%%-%ds %%-%ds %%-%ds %%-%ds %%s\n", kindWidth, providerWidth, idWidth, stateWidth)
	fmt.Printf(format, "KIND", "PROVIDER", "ID", "STATE", "NAME")
	for _, device := range devices {
		selected := ""
		if device.Selected {
			selected = " *"
		}
		note := ""
		if device.Note != "" {
			note = " (" + device.Note + ")"
		}
		fmt.Printf(format,
			device.Kind,
			device.Provider,
			device.ID,
			device.State,
			device.Name+selected+note,
		)
	}
}

func maxMediaColumnWidth(header string, devices []mediadevices.Device, value func(mediadevices.Device) string) int {
	width := len(header)
	for _, device := range devices {
		if size := len(strings.TrimSpace(value(device))); size > width {
			width = size
		}
	}
	return width + 1
}
