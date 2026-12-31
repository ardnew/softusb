package windows

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestPackedHubConnectionRecord(t *testing.T) {
	raw := []byte{
		7,
		0,
		0,
		0,
		18,
		1,
		0,
		2,
		0,
		0,
		0,
		64,
		0x34,
		0x12,
		0x78,
		0x56,
		0,
		1,
		1,
		2,
		3,
		1,
		9,
		2,
		0,
		0x7f,
		0,
		4,
		3,
		2,
		1,
		1,
		0,
		0,
		0,
	}
	got, code := decodeHubConnection(raw)
	if code != usb.OK {
		t.Fatal(code)
	}
	if got.ConnectionIndex != 7 || got.DeviceAddress != 127 ||
		got.CurrentConfigurationValue != 9 ||
		got.Speed != 2 ||
		got.NumberOfOpenPipes != 0x01020304 ||
		got.ConnectionStatus != 1 ||
		got.DeviceDescriptor.VendorID != 0x1234 ||
		got.DeviceDescriptor.ProductID != 0x5678 {
		t.Fatalf("packed hub record: %+v", got)
	}
	if _, code = decodeHubConnection(raw[:34]); code != usb.ShortBuffer {
		t.Fatalf("truncated record: %v", code)
	}
	raw[5] = 5
	if _, code = decodeHubConnection(raw); code != usb.Malformed {
		t.Fatalf("invalid device descriptor: %v", code)
	}
}

func TestDisconnectedHubConnectionSkipsDescriptorDecode(t *testing.T) {
	raw := make([]byte, hubConnectionHeaderBytes)
	raw[31] = 2 // Disconnected; descriptor bytes remain zero.
	got, code := decodeHubConnection(raw)
	if code != usb.OK {
		t.Fatalf("decode disconnected record: %v", code)
	}
	if got.ConnectionStatus != 2 || got.DeviceDescriptor != (usb.DeviceDescriptor{}) {
		t.Fatalf("disconnected record: %+v", got)
	}
}

func TestDecodeHubInfo(t *testing.T) {
	raw := make([]byte, hubNodeInfoBytes)
	raw[4] = 9  // bDescriptorLength
	raw[5] = 41 // bDescriptorType (HUB)
	raw[6] = 6  // bNumberOfPorts
	ports, code := decodeHubInfo(raw)
	if code != usb.OK || ports != 6 {
		t.Fatalf("decodeHubInfo = (%d, %v), want (6, OK)", ports, code)
	}
	if _, code = decodeHubInfo(raw[:6]); code != usb.ShortBuffer {
		t.Fatalf("truncated hub info = %v, want ShortBuffer", code)
	}
	raw[0] = 1 // UsbMIParent
	if _, code = decodeHubInfo(raw); code != usb.Malformed {
		t.Fatalf("non-hub node type = %v, want Malformed", code)
	}
}

func TestDecodeHubConnectionV2(t *testing.T) {
	raw := make([]byte, hubConnectionV2Bytes)
	raw[12] = 0x05 // SuperSpeed + SuperSpeedPlus operating
	ss, ssp, code := decodeHubConnectionV2(raw)
	if code != usb.OK || !ss || !ssp {
		t.Fatalf("decodeHubConnectionV2(0x05) = (%v, %v, %v), want (true, true, OK)", ss, ssp, code)
	}
	raw[12] = 0x01 // SuperSpeed only
	ss, ssp, code = decodeHubConnectionV2(raw)
	if code != usb.OK || !ss || ssp {
		t.Fatalf("decodeHubConnectionV2(0x01) = (%v, %v, %v), want (true, false, OK)", ss, ssp, code)
	}
	if _, _, code = decodeHubConnectionV2(raw[:15]); code != usb.ShortBuffer {
		t.Fatalf("truncated v2 = %v, want ShortBuffer", code)
	}
}
