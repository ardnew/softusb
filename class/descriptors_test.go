package class

import (
	"testing"

	"github.com/ardnew/softusb/device"
	"github.com/ardnew/softusb/usb"
)

func TestHIDDescriptorAndReportDescriptorRequests(t *testing.T) {
	report := []byte{0x05, 0x01, 0x09, 0x02}
	var raw [9]byte
	if code := (HIDDescriptor{BCDHID: 0x0111, CountryCode: 0, ReportDescriptor: report}).MarshalTo(
		raw[:],
	); code != usb.OK {
		t.Fatal(code)
	}
	h := HID{Interface: 6, HIDClassDescriptor: raw[:], ReportDescriptor: report}
	var scratch [32]byte
	reply, code := h.Control(
		usb.Setup{
			RequestType: 0x81,
			Request:     6,
			Value:       0x2100,
			Index:       6,
			Length:      9,
		},
		scratch[:],
	)
	if code != usb.OK || reply.Kind != device.DataIN || len(reply.Data) != 9 ||
		reply.Data[1] != 0x21 {
		t.Fatalf("HID descriptor: %#v %v", reply, code)
	}
	reply, code = h.Control(
		usb.Setup{
			RequestType: 0x81,
			Request:     6,
			Value:       0x2200,
			Index:       6,
			Length:      2,
		},
		scratch[:],
	)
	if code != usb.OK || len(reply.Data) != 2 || reply.Data[0] != report[0] {
		t.Fatalf("report descriptor: %#v %v", reply, code)
	}
}
