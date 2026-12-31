package class

import (
	"testing"
	"time"

	"github.com/ardnew/softusb/usb"
)

type interruptConsumer struct {
	input  byte
	output []byte
}

func (c *interruptConsumer) ReadReport(
	_ uint8,
	id uint8,
	dst []byte,
) (int, usb.Code) {
	if id != 2 || len(dst) != 1 {
		return 0, usb.Malformed
	}
	dst[0] = c.input
	return 1, usb.OK
}

func (c *interruptConsumer) WriteReport(
	_ uint8,
	id uint8,
	payload []byte,
) usb.Code {
	if id != 3 || len(payload) != 1 {
		return usb.Malformed
	}
	c.output = append(c.output[:0], payload...)
	return usb.OK
}

func TestHIDInterruptReportsPreserveIDsAndIdle(t *testing.T) {
	consumer := &interruptConsumer{input: 5}
	h := &HID{
		Interface: 2,
		ReportDescriptor: []byte{
			0x05,
			1,
			0x09,
			6,
			0xa1,
			1,
			0x85,
			2,
			0x75,
			8,
			0x95,
			1,
			0x81,
			2,
			0x85,
			3,
			0x75,
			8,
			0x95,
			1,
			0x91,
			2,
			0xc0,
		},
		Reports: []HIDReport{
			{Type: HIDInputReport, ID: 2, Buffer: make([]byte, 1)},
			{Type: HIDOutputReport, ID: 3, Buffer: make([]byte, 1)},
		},
		GetReport: consumer,
		SetReport: consumer,
		Idle:      []HIDIdle{{ID: 2, Duration: 1}},
	}
	if code := h.Validate(); code != usb.OK {
		t.Fatal(code)
	}
	now := time.Unix(100, 0)
	var packet [2]byte
	if n, ready, code := h.ReadInterruptIn(
		now,
		packet[:],
	); code != usb.OK || !ready || n != 2 ||
		packet != [2]byte{2, 5} {
		t.Fatalf(
			"first report=%v n=%d ready=%v code=%v",
			packet,
			n,
			ready,
			code,
		)
	}
	if n, ready, code := h.ReadInterruptIn(
		now.Add(3*time.Millisecond),
		packet[:],
	); code != usb.OK || ready ||
		n != 0 {
		t.Fatalf(
			"report before idle deadline n=%d ready=%v code=%v",
			n,
			ready,
			code,
		)
	}
	if n, ready, code := h.ReadInterruptIn(
		now.Add(4*time.Millisecond),
		packet[:],
	); code != usb.OK || !ready || n != 2 ||
		packet != [2]byte{2, 5} {
		t.Fatalf("idle resend=%v n=%d ready=%v code=%v", packet, n, ready, code)
	}
	if code := h.WriteInterruptOut(
		[]byte{3, 9},
	); code != usb.OK || len(consumer.output) != 1 ||
		consumer.output[0] != 9 {
		t.Fatalf("output=%v code=%v", consumer.output, code)
	}
	if code := h.WriteInterruptOut([]byte{3, 9, 0}); code != usb.Malformed {
		t.Fatalf("overlong output accepted: %v", code)
	}
}

func TestHIDReportDescriptorRejectsTruncation(t *testing.T) {
	for _, descriptor := range [][]byte{{0x05}, {0xfe}, {0xfe, 3, 1, 0}, {0x75, 8, 0x95, 1, 0x81, 2}} {
		var layout hidReportLayout
		if code := parseHIDReportDescriptor(
			descriptor,
			&layout,
		); code != usb.Malformed {
			t.Fatalf("descriptor %v: %v", descriptor, code)
		}
	}
}
