//go:build linux && (amd64 || arm64)

// Package linux implements single-owner Linux usbfs managed-host access.
// It does not detach drivers, reset devices, or change power settings.
package linux

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/ardnew/softusb/usb"
)

// DeviceInfo is one sysfs observation, not authority to claim an interface.
// Open rechecks its private identity against the opened node and sysfs object.
// A zero Speed denotes signaling outside this USB 2.0 adapter's scope.
type DeviceInfo struct {
	SystemPath string
	Bus        uint16
	// Address is the kernel device number used in Node, not a wire-address
	// observation.
	Address             uint8
	VendorID, ProductID uint16
	Speed               usb.Speed
	identity            fileIdentity
}
type fileIdentity struct {
	Inode  uint64
	Change syscall.Timespec
}

func (d DeviceInfo) Node() string { return fmt.Sprintf("/dev/bus/usb/%03d/%03d", d.Bus, d.Address) }

// Discover reads cached metadata. It neither opens USB nodes nor sends
// requests. Removal races are skipped. Other read failures return partial data
// and an error.
func Discover() ([]DeviceInfo, error) {
	const root = "/sys/bus/usb/devices"
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	devices := make([]DeviceInfo, 0, len(entries))
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ":") {
			continue
		}
		path := filepath.Join(root, entry.Name())
		d, e := inspectDevice(path)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			return devices, e
		}
		devices = append(devices, d)
	}
	return devices, nil
}

func attribute(path, name string, base, bits int) (uint64, error) {
	data, err := os.ReadFile(filepath.Join(path, name))
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(strings.TrimSpace(string(data)), base, bits)
}

func inspectDevice(path string) (DeviceInfo, error) {
	var d DeviceInfo
	stat, err := os.Stat(path)
	if err != nil {
		return d, err
	}
	st, ok := stat.Sys().(*syscall.Stat_t)
	if !ok {
		return d, usb.Unsupported
	}
	d.SystemPath = path
	d.identity = fileIdentity{st.Ino, st.Ctim}
	for _, field := range []struct {
		name       string
		base, bits int
		out        *uint16
	}{
		{"busnum", 10, 16, &d.Bus}, {"idVendor", 16, 16, &d.VendorID}, {"idProduct", 16, 16, &d.ProductID},
	} {
		value, e := attribute(path, field.name, field.base, field.bits)
		if e != nil {
			return DeviceInfo{}, e
		}
		*field.out = uint16(value)
	}
	address, err := attribute(path, "devnum", 10, 7)
	if err != nil || address == 0 {
		if err == nil {
			err = usb.Malformed
		}
		return DeviceInfo{}, err
	}
	d.Address = uint8(address)
	speed, err := os.ReadFile(filepath.Join(path, "speed"))
	if err != nil {
		return DeviceInfo{}, err
	}
	switch strings.TrimSpace(string(speed)) {
	case "1.5":
		d.Speed = usb.Low
	case "12":
		d.Speed = usb.Full
	case "480":
		d.Speed = usb.High
	}
	return d, nil
}

func currentConfiguration(info DeviceInfo) (uint8, error) {
	current, err := inspectDevice(info.SystemPath)
	if err != nil {
		return 0, err
	}
	if current != info {
		return 0, usb.Stale
	}
	data, err := os.ReadFile(
		filepath.Join(info.SystemPath, "bConfigurationValue"),
	)
	if err != nil {
		return 0, err
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return 0, nil
	} // The native sysfs contract for unconfigured devices.
	value, err := strconv.ParseUint(text, 10, 8)
	return uint8(value), err
}

func currentAlternate(
	info DeviceInfo,
	configuration, number uint8,
) (uint8, error) {
	name := fmt.Sprintf(
		"%s:%d.%d",
		filepath.Base(info.SystemPath),
		configuration,
		number,
	)
	value, err := attribute(
		filepath.Join(info.SystemPath, name),
		"bAlternateSetting",
		10,
		8,
	)
	return uint8(value), err
}
