//go:build darwin && cgo

package main

import (
	"fmt"

	"github.com/ardnew/softusb/adapters/darwin"
)

func collectNodes(verbose bool) ([]Node, error) {
	h, err := darwin.NewHost(darwin.Options{
		AttachmentCapacity: 1,
		InterfaceCapacity:  1,
		EndpointCapacity:   1,
	})
	if err != nil {
		return nil, err
	}
	defer h.Close()

	infos, err := h.Devices()
	if err != nil {
		return nil, err
	}
	nodes := make([]Node, 0, len(infos))
	for _, info := range infos {
		s, err := h.Inspect(info.ID)
		if err != nil {
			continue
		}
		bus, portPath := parseDarwinLocationID(s.LocationID)
		node := Node{
			Bus:          bus,
			PortPath:     portPath,
			Address:      s.Address,
			VendorID:     s.VendorID,
			ProductID:    s.ProductID,
			Class:        s.DeviceClass,
			Speed:        s.Speed,
			SpeedLabel:   darwinSpeedLabel(s.NativeSpeed),
			Manufacturer: s.Manufacturer,
			Product:      s.Product,
			Serial:       s.Serial,
			IsHub:        s.DeviceClass == 0x09,
			IsRootHub:    len(portPath) == 0,
		}
		if verbose {
			dev := s.Device
			node.Device = &dev
			for idx := uint8(0); idx < s.Device.NumConfigurations; idx++ {
				raw, cfgErr := h.InspectConfig(info.ID, idx)
				if cfgErr != nil {
					node.Lint = append(node.Lint, LintFinding{
						Severity: "warn",
						Scope:    fmt.Sprintf("config[%d]", idx),
						Message:  fmt.Sprintf("configuration descriptor unavailable: %v", cfgErr),
					})
					break
				}
				node.RawConfigs = append(node.RawConfigs, raw)
			}
		}
		nodes = append(nodes, node)
	}
	return nodes, nil
}

func darwinSpeedLabel(native uint8) string {
	switch native {
	case 1: // kIOUSBHostConnectionSpeedFull
		return "12M"
	case 2: // kIOUSBHostConnectionSpeedLow
		return "1.5M"
	case 3: // kIOUSBHostConnectionSpeedHigh
		return "480M"
	case 4: // kIOUSBHostConnectionSpeedSuper
		return "5000M"
	case 5: // kIOUSBHostConnectionSpeedSuperPlus
		return "10000M"
	case 6: // kIOUSBHostConnectionSpeedSuperPlusBy2
		return "20000M"
	default:
		return ""
	}
}
