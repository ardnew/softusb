package main

import (
	"strings"
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestAnalyzeWebUSBAndMSOS20Clean(t *testing.T) {
	dev := []byte{
		18, usb.DescriptorDevice, 0x01, 0x02, 0x00, 0x00, 0x00, 64,
		0x09, 0x12, 0x01, 0x00, 0x00, 0x01, 1, 2, 3, 1,
	}
	cfg := []byte{
		9, usb.DescriptorConfiguration, 32, 0, 1, 1, 0, 0x80, 50,
		9, usb.DescriptorInterface, 0, 0, 2, 0xff, 0x00, 0x00, 0,
		7, usb.DescriptorEndpoint, 0x01, 0x02, 64, 0, 0,
		7, usb.DescriptorEndpoint, 0x81, 0x02, 64, 0, 0,
	}

	var compat [20]byte
	_ = usb.MSOS20WinUSBCompatibleID().MarshalTo(compat[:])
	var setBuf [64]byte
	setLen, c := usb.MarshalMSOS20DescriptorSet(setBuf[:], 0, compat[:])
	if c != usb.OK {
		t.Fatalf("MarshalMSOS20DescriptorSet: %v", c)
	}

	var webCap [24]byte
	_ = (usb.WebUSBPlatformCapability{VendorCode: 0x21, LandingPage: 1}).MarshalTo(webCap[:])
	var msCap [28]byte
	_ = (usb.MSOS20PlatformCapability{DescriptorSetLength: uint16(setLen), VendorCode: 0x22}).MarshalTo(msCap[:])
	var bos [64]byte
	bosLen, c := usb.MarshalBOS(bos[:], webCap[:], msCap[:])
	if c != usb.OK {
		t.Fatalf("MarshalBOS: %v", c)
	}

	var urlBuf [64]byte
	urlLen, c := usb.EncodeWebUSBURL(urlBuf[:], usb.WebUSBSchemeHTTPS, "softusb.example/app")
	if c != usb.OK {
		t.Fatalf("EncodeWebUSBURL: %v", c)
	}

	rep := Analyze(dev, [][]byte{cfg}, bos[:bosLen], urlBuf[:urlLen], setBuf[:setLen], DeviceMeta{
		Manufacturer: "softusb",
		Product:      "Test Gadget",
		Serial:       "SN-001",
	})
	if len(rep.Findings) != 0 {
		t.Fatalf("unexpected findings: %+v", rep.Findings)
	}
	if rep.BOS.WebUSB == nil || rep.BOS.LandingPageURL != "https://softusb.example/app" {
		t.Fatalf("WebUSB BOS not decoded: %+v", rep.BOS)
	}
	if rep.BOS.MSOS20 == nil || !rep.BOS.MSOS20SetValid {
		t.Fatalf("MS OS 2.0 not decoded/validated: %+v", rep.BOS)
	}

	text := FormatText(rep)
	for _, want := range []string{"1209:0001", "EP 0x01", "EP 0x81", "https://softusb.example/app", "SetValid=true", "0 findings"} {
		if !strings.Contains(text, want) {
			t.Fatalf("FormatText missing %q:\n%s", want, text)
		}
	}
	htmlOut := FormatHTML(rep)
	if !strings.Contains(htmlOut, "https://softusb.example/app") || !strings.Contains(htmlOut, "0 findings") {
		t.Fatalf("FormatHTML missing expected content:\n%s", htmlOut)
	}
}

func TestAnalyzeFlagsProtectedClassAndBadBOSVersion(t *testing.T) {
	dev := []byte{
		18, usb.DescriptorDevice, 0x00, 0x02, 0x00, 0x00, 0x00, 64, // bcdUSB 2.00
		0x09, 0x12, 0x02, 0x00, 0x00, 0x01, 0, 0, 0, 1,
	}
	cfg := []byte{
		9, usb.DescriptorConfiguration, 18, 0, 1, 1, 0, 0x80, 50,
		9, usb.DescriptorInterface, 0, 0, 0, 0x03, 0x00, 0x00, 0, // HID (protected)
	}
	var webCap [24]byte
	_ = (usb.WebUSBPlatformCapability{VendorCode: 0x21}).MarshalTo(webCap[:])
	var bos [32]byte
	bosLen, _ := usb.MarshalBOS(bos[:], webCap[:])

	rep := Analyze(dev, [][]byte{cfg}, bos[:bosLen], nil, nil, DeviceMeta{})
	hasHIDWarn, hasBOSErr := false, false
	for _, f := range rep.Findings {
		if f.Severity == "warn" && strings.Contains(f.Message, "HID") {
			hasHIDWarn = true
		}
		if f.Severity == "error" && f.Scope == "bos" {
			hasBOSErr = true
		}
	}
	if !hasHIDWarn || !hasBOSErr {
		t.Fatalf("expected HID warn and BOS version error, got: %+v", rep.Findings)
	}
}
