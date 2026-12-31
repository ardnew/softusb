package class

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestCDCLineCodingPSTNFieldValidation(t *testing.T) {
	old := CDCLineCoding{Rate: 57600, StopBits: 0, Parity: 0, DataBits: 8}
	consumer := &testCDCConsumer{}
	c := CDCACM{ControlInterface: 2, LineCoding: old, SetLineCoding: consumer}
	setup := usb.Setup{RequestType: 0x21, Request: 0x20, Index: 2, Length: 7}
	invalid := [][7]byte{
		{1, 0, 0, 0, 3, 0, 8}, // reserved stop-bit encoding
		{1, 0, 0, 0, 0, 5, 8}, // reserved parity encoding
		{1, 0, 0, 0, 0, 0, 9}, // unsupported data-bit count
	}
	for _, data := range invalid {
		if code := c.ControlOUT(setup, data[:]); code != usb.Malformed {
			t.Fatalf("accepted invalid coding %v: %v", data, code)
		}
		if c.LineCoding != old {
			t.Fatalf("invalid coding changed state: %#v", c.LineCoding)
		}
	}
	// The CDC wire table allows each stop-bit encoding with every supported
	// data-bit count; backend-specific restrictions belong in the consumer.
	valid15 := [7]byte{1, 0, 0, 0, 1, 0, 8}
	if code := c.ControlOUT(
		setup,
		valid15[:],
	); code != usb.OK || c.LineCoding.StopBits != 1 ||
		c.LineCoding.DataBits != 8 {
		t.Fatalf("rejected table-valid line coding: %v %#v", code, c.LineCoding)
	}
}
