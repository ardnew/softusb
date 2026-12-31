package class

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestHIDBufferedByteMainItemLayout(t *testing.T) {
	// A vendor Application collection with a three-byte Buffered Bytes input.
	// Bit 8 requires a two-byte Main item; its payload layout is still three
	// bytes.
	descriptor := []byte{
		0x06,
		0,
		0xff,
		0x09,
		1,
		0xa1,
		1,
		0x75,
		8,
		0x95,
		3,
		0x82,
		0,
		1,
		0xc0,
	}
	h := HID{
		ReportDescriptor: descriptor,
		Reports: []HIDReport{
			{Type: HIDInputReport, Buffer: make([]byte, 3)},
		},
	}
	if code := h.Validate(); code != usb.OK {
		t.Fatal("valid Buffered Bytes input rejected", code)
	}
	h.Reports[0].Buffer = h.Reports[0].Buffer[:2]
	if code := h.Validate(); code != usb.Malformed {
		t.Fatal("descriptor/buffer mismatch accepted", code)
	}
}
