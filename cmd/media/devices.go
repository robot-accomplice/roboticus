package media

import (
	"fmt"
	"strings"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/mediadevices"
)

func printMediaDevices(devices []mediadevices.Device) {
	if len(devices) == 0 {
		fmt.Println("No media devices found.")
		return
	}
	fmt.Println(formatMediaDevicesTable(devices, cmdutil.CLITheme()))
}

func formatMediaDevicesTable(devices []mediadevices.Device, theme *core.Theme) string {
	kindWidth := maxMediaColumnWidth("KIND", devices, func(device mediadevices.Device) string { return device.Kind })
	providerWidth := maxMediaColumnWidth("PROVIDER", devices, func(device mediadevices.Device) string { return device.Provider })
	idWidth := maxMediaColumnWidth("ID", devices, func(device mediadevices.Device) string { return device.ID })
	stateWidth := maxMediaColumnWidth("STATE", devices, func(device mediadevices.Device) string { return device.State })
	columns := []core.CLITableColumn{
		{Header: "KIND"},
		{Header: "PROVIDER"},
		{Header: "ID"},
		{Header: "STATE"},
		{Header: "NAME"},
	}
	rows := make([][]string, 0, len(devices))
	for _, device := range devices {
		selected := ""
		if device.Selected {
			selected = " *"
		}
		note := ""
		if device.Note != "" {
			note = " (" + device.Note + ")"
		}
		rows = append(rows, []string{
			device.Kind,
			device.Provider,
			device.ID,
			device.State,
			device.Name + selected + note,
		})
	}
	// Preserve existing max-string-plus-padding column intent while using the
	// shared renderer for coloring, visible-width accounting, and separators.
	columns[0].Header = padMediaHeader(columns[0].Header, kindWidth)
	columns[1].Header = padMediaHeader(columns[1].Header, providerWidth)
	columns[2].Header = padMediaHeader(columns[2].Header, idWidth)
	columns[3].Header = padMediaHeader(columns[3].Header, stateWidth)
	return theme.CLITable("", columns, rows)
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

func padMediaHeader(header string, width int) string {
	if width <= len(header) {
		return header
	}
	return header + strings.Repeat(" ", width-len(header))
}
