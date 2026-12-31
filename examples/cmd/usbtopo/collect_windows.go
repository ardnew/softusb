//go:build windows && (amd64 || arm64)

package main

import (
	"slices"

	"github.com/ardnew/softusb/adapters/windows"
)

func collectNodes(verbose bool) ([]Node, error) {
	var (
		devices []windows.HubDevice
		err     error
	)
	if verbose {
		devices, err = windows.DiscoverHubDevicesWithDescriptors()
	} else {
		devices, err = windows.DiscoverHubDevices()
	}
	if len(devices) == 0 {
		return nil, err
	}
	// Assign deterministic 1-based bus numbers by sorting root hub IDs.
	busIDs := make([]string, 0)
	seen := make(map[string]struct{})
	for _, d := range devices {
		if _, ok := seen[d.BusID]; !ok {
			seen[d.BusID] = struct{}{}
			busIDs = append(busIDs, d.BusID)
		}
	}
	slices.Sort(busIDs)
	busNum := make(map[string]uint16, len(busIDs))
	for i, id := range busIDs {
		busNum[id] = uint16(i + 1)
	}

	nodes := make([]Node, 0, len(devices))
	for _, d := range devices {
		node := Node{
			Bus:          busNum[d.BusID],
			BusID:        d.BusID,
			PortPath:     d.PortPath,
			Address:      d.Address,
			VendorID:     d.VendorID,
			ProductID:    d.ProductID,
			Class:        d.DeviceClass,
			Speed:        d.Speed,
			SpeedLabel:   windowsSpeedLabel(d),
			Manufacturer: d.Manufacturer,
			Product:      d.Product,
			Serial:       d.Serial,
			IsHub:        d.IsHub,
			IsRootHub:    d.IsRootHub,
		}
		if verbose && !d.IsRootHub {
			dev := d.Device
			node.Device = &dev
			node.RawConfigs = d.RawConfigs
			if dev.NumConfigurations > 0 && len(d.RawConfigs) == 0 {
				node.Lint = append(node.Lint, LintFinding{
					Severity: "warn",
					Scope:    "config",
					Message:  "configuration descriptors unavailable from hub",
				})
			}
		}
		nodes = append(nodes, node)
	}
	return nodes, err
}

func windowsSpeedLabel(d windows.HubDevice) string {
	if d.IsRootHub {
		return ""
	}
	if d.SuperSpeedPlus {
		return "10000M+"
	}
	if d.SuperSpeed || d.NativeSpeed == 3 {
		return "5000M"
	}
	switch d.NativeSpeed {
	case 0:
		return "1.5M"
	case 1:
		return "12M"
	case 2:
		return "480M"
	default:
		return ""
	}
}
