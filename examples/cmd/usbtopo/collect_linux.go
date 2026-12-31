//go:build linux && (amd64 || arm64)

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/ardnew/softusb/adapters/linux"
)

func collectNodes(verbose bool) ([]Node, error) {
	devices, err := linux.Discover()
	nodes := make([]Node, 0, len(devices))
	for _, d := range devices {
		base := filepath.Base(d.SystemPath)
		bus, portPath, isRoot, ok := parseLinuxPortPath(base)
		if !ok {
			bus = d.Bus
		}
		class := readHexUint8(filepath.Join(d.SystemPath, "bDeviceClass"))
		speedLabel := readLinuxSpeed(d.SystemPath)
		product := readTrimmed(filepath.Join(d.SystemPath, "product"))
		ifaces := readLinuxInterfaces(d.SystemPath, base)
		node := Node{
			Bus:        bus,
			PortPath:   portPath,
			Address:    d.Address,
			VendorID:   d.VendorID,
			ProductID:  d.ProductID,
			Class:      class,
			Speed:      d.Speed,
			SpeedLabel: speedLabel,
			Product:    product,
			IsHub:      class == 0x09 || isRoot,
			IsRootHub:  isRoot,
			Interfaces: ifaces,
		}
		if verbose {
			node.Manufacturer = readTrimmed(filepath.Join(d.SystemPath, "manufacturer"))
			node.Serial = readTrimmed(filepath.Join(d.SystemPath, "serial"))
			if blob, readErr := os.ReadFile(filepath.Join(d.SystemPath, "descriptors")); readErr == nil {
				dev, cfgs, findings := SplitDescriptorBlob(blob)
				node.Device = dev
				node.RawConfigs = cfgs
				node.Lint = findings
			}
		}
		nodes = append(nodes, node)
	}
	return nodes, err
}

func readLinuxSpeed(sysfsPath string) string {
	s := readTrimmed(filepath.Join(sysfsPath, "speed"))
	if s == "" {
		return ""
	}
	return s + "M"
}

func readLinuxInterfaces(sysfsPath, devName string) []InterfaceInfo {
	entries, err := os.ReadDir(sysfsPath)
	if err != nil {
		return nil
	}
	prefix := devName + ":"
	var ifaces []InterfaceInfo
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		dir := filepath.Join(sysfsPath, entry.Name())
		num := readHexUint8(filepath.Join(dir, "bInterfaceNumber"))
		cls := readHexUint8(filepath.Join(dir, "bInterfaceClass"))
		driver := ""
		if target, err := os.Readlink(filepath.Join(dir, "driver")); err == nil {
			driver = filepath.Base(target)
		}
		ifaces = append(ifaces, InterfaceInfo{
			Number: num,
			Class:  cls,
			Driver: driver,
		})
	}
	slices.SortFunc(ifaces, func(a, b InterfaceInfo) int {
		if a.Number < b.Number {
			return -1
		}
		if a.Number > b.Number {
			return 1
		}
		return 0
	})
	return ifaces
}

func readTrimmed(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func readHexUint8(path string) uint8 {
	v, err := strconv.ParseUint(readTrimmed(path), 16, 8)
	if err != nil {
		return 0
	}
	return uint8(v)
}
