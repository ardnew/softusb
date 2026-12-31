package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ardnew/softusb/usb"
)

func sampleUSB2HIDBlob() []byte {
	dev := []byte{
		18, 1, 0x00, 0x02, // bLength, DEVICE, bcdUSB 2.00
		0x00, 0x00, 0x00, 64, // class 0, ep0=64
		0x50, 0x1d, 0x5b, 0x61, // VID 1d50, PID 615b
		0x00, 0x01, 0, 0, 0, 1, // bcdDevice 1.00, 1 config
	}
	cfg := []byte{
		9, 2, 34, 0, 1, 1, 0, 0x80, 50, // Config 1, total=34, 1 iface
		9, 4, 0, 0, 1, 0x03, 0x00, 0x00, 0, // Interface 0 alt 0, HID, 1 ep
		9, 0x21, 0x11, 0x01, 0, 1, 0x22, 63, 0, // HID 1.11, reportLen=63
		7, 5, 0x81, 0x03, 64, 0, 1, // EP 0x81 Interrupt IN, maxPkt=64
	}
	return append(dev, cfg...)
}

func sampleSuperSpeedBulkBlob(withCompanion bool) []byte {
	dev := []byte{
		18, 1, 0x00, 0x03, // bcdUSB 3.00
		0x00, 0x00, 0x00, 9, // ep0 = 2^9 = 512
		0xbc, 0x0b, 0x28, 0xab,
		0x00, 0x01, 0, 0, 0, 1,
	}
	var cfg []byte
	if withCompanion {
		cfg = []byte{
			9, 2, 44, 0, 1, 1, 0, 0x80, 50,
			9, 4, 0, 0, 2, 0x08, 0x06, 0x50, 0, // Mass Storage BOT
			7, 5, 0x81, 0x02, 0x00, 0x04, 0, // Bulk IN 1024
			6, 0x30, 15, 0, 0, 0, // SS Companion
			7, 5, 0x02, 0x02, 0x00, 0x04, 0, // Bulk OUT 1024
			6, 0x30, 15, 0, 0, 0, // SS Companion
		}
	} else {
		cfg = []byte{
			9, 2, 32, 0, 1, 1, 0, 0x80, 50,
			9, 4, 0, 0, 2, 0x08, 0x06, 0x50, 0,
			7, 5, 0x81, 0x02, 0x00, 0x04, 0,
			7, 5, 0x02, 0x02, 0x00, 0x04, 0,
		}
	}
	return append(dev, cfg...)
}

func TestSplitAndLintUSB2HID(t *testing.T) {
	dev, cfgs, splitFindings := SplitDescriptorBlob(sampleUSB2HIDBlob())
	if len(splitFindings) != 0 || dev == nil || len(cfgs) != 1 {
		t.Fatalf("SplitDescriptorBlob = (%v, %d, %v)", dev, len(cfgs), splitFindings)
	}
	n := Node{
		Bus: 1, PortPath: []uint8{2}, Address: 4,
		VendorID: dev.VendorID, ProductID: dev.ProductID,
		Speed: usb.Full, Device: dev, RawConfigs: cfgs,
	}
	n.Lint = LintNode(&n)
	if len(n.Lint) != 0 {
		t.Fatalf("unexpected lint findings on valid HID device: %+v", n.Lint)
	}

	var buf bytes.Buffer
	RenderVerbose(&buf, BuildTree([]Node{n}))
	out := buf.String()
	for _, want := range []string{
		"Device Descriptor: bcdUSB=2.00",
		"HID Descriptor: bcdHID=1.11",
		"Endpoint 0x81 (IN Interrupt): maxPkt=64",
		"usb-lint: OK",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in verbose output:\n%s", want, out)
		}
	}
}

func TestLintCatchesUSB2Violation(t *testing.T) {
	blob := sampleUSB2HIDBlob()
	blob[7] = 17 // invalid MaxPacketSize0 for USB 2.0
	dev, cfgs, _ := SplitDescriptorBlob(blob)
	n := Node{
		Bus: 1, PortPath: []uint8{1}, Address: 2,
		Speed: usb.High, Device: dev, RawConfigs: cfgs,
	}
	findings := LintNode(&n)
	if len(findings) == 0 {
		t.Fatal("expected lint error for invalid bMaxPacketSize0")
	}
}

func TestLintSuperSpeedDevice(t *testing.T) {
	dev, cfgs, _ := SplitDescriptorBlob(sampleSuperSpeedBulkBlob(true))
	okNode := Node{
		Bus: 2, PortPath: []uint8{3}, Address: 2,
		SpeedLabel: "5000M", Device: dev, RawConfigs: cfgs,
	}
	if findings := LintNode(&okNode); len(findings) != 0 {
		t.Fatalf("unexpected findings on valid SuperSpeed BOT device: %+v", findings)
	}

	dev2, cfgs2, _ := SplitDescriptorBlob(sampleSuperSpeedBulkBlob(false))
	badNode := Node{
		Bus: 2, PortPath: []uint8{4}, Address: 3,
		SpeedLabel: "10000M+", Device: dev2, RawConfigs: cfgs2,
	}
	findings := LintNode(&badNode)
	if len(findings) < 2 {
		t.Fatalf("expected missing SS companion errors, got %+v", findings)
	}
}
