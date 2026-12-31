package class

import (
	"testing"

	"github.com/ardnew/softusb/device"
	"github.com/ardnew/softusb/usb"
)

func TestHIDProtocolDefaultsToReportMode(t *testing.T) {
	h := HID{Interface: 3, Boot: true}
	var scratch [1]byte
	reply, code := h.Control(
		usb.Setup{RequestType: 0xa1, Request: 3, Index: 3, Length: 1},
		scratch[:],
	)
	if code != usb.OK || reply.Kind != device.DataIN || scratch[0] != 1 {
		t.Fatalf("default report protocol: %#v %v", reply, code)
	}
}

func TestHIDRejectsInvalidDeclarationsAndOUTBeforeStatus(t *testing.T) {
	bad := HID{
		ReportDescriptor: []byte{1},
		Reports: []HIDReport{
			{Type: 9, ID: 1, Buffer: make([]byte, 1)},
		},
	}
	if bad.Validate() != usb.Malformed {
		t.Fatal("accepted invalid report type")
	}
	bad = HID{
		ReportDescriptor: []byte{1},
		Reports: []HIDReport{
			{Type: HIDInputReport, ID: 1, Buffer: make([]byte, 1)},
			{Type: HIDInputReport, ID: 1, Buffer: make([]byte, 1)},
		},
	}
	if bad.Validate() != usb.Malformed {
		t.Fatal("accepted duplicate report ID/type")
	}
	bad = HID{
		ReportDescriptor: []byte{1},
		Reports: []HIDReport{
			{Type: HIDInputReport, ID: 0, Buffer: make([]byte, 1)},
			{Type: HIDOutputReport, ID: 1, Buffer: make([]byte, 1)},
		},
	}
	if bad.Validate() != usb.Malformed {
		t.Fatal("accepted mixed numbered and unnumbered reports")
	}
	calls := 0
	consumer := &testReportConsumer{calls: &calls}
	h := HID{
		Interface: 2,
		Reports: []HIDReport{
			{Type: HIDOutputReport, ID: 1, Buffer: make([]byte, 2)},
		},
		SetReport: consumer,
	}
	setup := usb.Setup{
		RequestType: 0x21,
		Request:     9,
		Value:       uint16(HIDOutputReport)<<8 | 1,
		Index:       2,
		Length:      2,
	}
	if _, code := h.Control(setup, nil); code == usb.OK || calls != 0 {
		t.Fatalf("accepted short SET_REPORT: %v calls=%d", code, calls)
	}
	setup.Length = 3
	if _, code := h.Control(setup, nil); code != usb.OK {
		t.Fatalf("valid SET_REPORT setup rejected: %v", code)
	}
	if code := h.ControlOUT(
		setup,
		[]byte{2, 5, 6},
	); code != usb.Malformed ||
		calls != 0 {
		t.Fatalf("accepted wrong report prefix: %v calls=%d", code, calls)
	}
	if code := h.ControlOUT(
		setup,
		[]byte{1, 5, 6},
	); code != usb.OK || calls != 1 ||
		h.Reports[0].Buffer[0] != 5 {
		t.Fatalf(
			"valid OUT not committed: %v calls=%d data=%v",
			code,
			calls,
			h.Reports[0].Buffer,
		)
	}
}
