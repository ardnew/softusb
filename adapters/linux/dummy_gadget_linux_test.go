//go:build linux && (amd64 || arm64)

package linux

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ardnew/softusb/adapters/linux/functionfs"
	"github.com/ardnew/softusb/adapters/linux/gadget"
)

const (
	dummyUDCName = "dummy_udc.0"
	dummyUDCPath = "/sys/devices/platform/dummy_udc.0/udc/dummy_udc.0"
	dummyVendor  = 0x1d6b
	dummyProduct = 0x0104
)

type dummyGadget struct {
	deployment *gadget.Deployment
	function   *functionfs.Session
	host       *Session
	serial     string
	tempDir    string
}

func startDummyGadget(t *testing.T) *dummyGadget {
	t.Helper()
	resolved, err := filepath.EvalSymlinks("/sys/class/udc/" + dummyUDCName)
	if err != nil {
		t.Fatalf("provision %s with dummy_hcd: %v", dummyUDCName, err)
	}
	if resolved != dummyUDCPath {
		t.Fatalf("refusing unexpected dummy UDC path %q", resolved)
	}
	function, err := os.ReadFile(filepath.Join(resolved, "function"))
	if err != nil {
		t.Fatalf("verify dummy UDC is unoccupied: %v", err)
	}
	if owner := strings.TrimSpace(string(function)); owner != "" {
		t.Fatalf("dummy UDC %s is already occupied by %q", dummyUDCName, owner)
	}
	// Do not let creating the ffs function autoload a kernel module.
	if _, err := os.Stat("/sys/module/usb_f_fs"); err != nil {
		t.Fatalf("load usb_f_fs before running the loopback: %v", err)
	}

	tempDir, err := os.MkdirTemp("", "softusb-dummy-")
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(tempDir)
	fixture := &dummyGadget{serial: name, tempDir: tempDir}
	t.Cleanup(func() {
		if err := fixture.close(); err != nil {
			t.Errorf("dummy gadget cleanup: %v", err)
		}
	})

	config := gadget.Config{
		ConfigFSRoot:       "/sys/kernel/config/usb_gadget",
		UDCClassRoot:       "/sys/class/udc",
		MountRoot:          tempDir,
		Name:               name,
		FunctionFSName:     name,
		MountPoint:         filepath.Join(tempDir, "functionfs"),
		VendorID:           dummyVendor,
		ProductID:          dummyProduct,
		BCDDevice:          0x0100,
		BCDUSB:             0x0200,
		ConfigurationValue: 1,
		Attributes:         0x80,
		MaxPowerMA:         100,
		Manufacturer:       "softusb",
		Product:            "Dummy FunctionFS echo",
		Serial:             name,
		Configuration:      "Vendor bulk echo",
	}
	fixture.deployment, err = gadget.New(config)
	if err != nil {
		t.Fatal(err)
	}
	if err = fixture.deployment.Create(); err != nil {
		t.Fatalf("create configfs gadget: %v", err)
	}
	if err = fixture.deployment.Mount(); err != nil {
		t.Fatalf("mount FunctionFS: %v", err)
	}

	fixture.function, err = functionfs.Open(
		fixture.deployment.FunctionFSPath(),
		functionfs.Options{
			Descriptors: functionfs.DescriptorSet{FullSpeed: []byte{
				9, 2, 32, 0, 1, 1, 0, 0x80, 50,
				9, 4, 0, 0, 2, 0xff, 0, 0, 0,
				7, 5, 1, 2, 64, 0, 0,
				7, 5, 0x81, 2, 64, 0, 0,
			}},
			Requests:      1,
			TransferBytes: 512,
			ControlBytes:  512,
		},
	)
	if err != nil {
		t.Fatalf("register FunctionFS descriptors: %v", err)
	}
	if err = fixture.deployment.Link(); err != nil {
		t.Fatalf("link FunctionFS: %v", err)
	}
	if err = fixture.deployment.Bind(dummyUDCName); err != nil {
		t.Fatalf("bind %s: %v", dummyUDCName, err)
	}
	return fixture
}

func (d *dummyGadget) close() error {
	var unbind, hostClose error
	if d.deployment != nil {
		unbind = d.deployment.Unbind()
	}
	if d.host != nil {
		hostClose = d.host.Close()
	}
	if unbind != nil {
		return errors.Join(unbind, hostClose)
	}
	if d.function != nil {
		if err := d.function.Close(); err != nil {
			return errors.Join(hostClose, err)
		}
	}
	if d.deployment != nil {
		if err := d.deployment.Close(); err != nil {
			return errors.Join(hostClose, err)
		}
	}
	return errors.Join(hostClose, os.Remove(d.tempDir))
}
