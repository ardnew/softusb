package class

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestBOTRejectsMaxLUNOutsideWireRange(t *testing.T) {
	resets := 0
	transport := &testBOTTransport{calls: &resets, halted: true, toggle: 1}
	b := BOT{Interface: 5, MaxLUN: 16, ResetTransport: transport}
	var scratch [1]byte
	_, code := b.Control(
		usb.Setup{RequestType: 0xa1, Request: 0xfe, Index: 5, Length: 1},
		scratch[:],
	)
	if code != usb.Malformed {
		t.Fatalf("GET_MAX_LUN accepted 16: %v", code)
	}
	b.ResetTransport = nil
	if code = b.BusReset(); code != usb.Unsupported {
		t.Fatalf("missing reset callback faked success: %v", code)
	}
}
