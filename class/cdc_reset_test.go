package class

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestCDCResetDeassertsLinesAndRetainsCoding(t *testing.T) {
	dtr, rts := false, false
	coding := CDCLineCoding{Rate: 57600, StopBits: 0, Parity: 0, DataBits: 8}
	consumer := &testCDCConsumer{dtr: &dtr, rts: &rts}
	c := CDCACM{
		ControlInterface:    6,
		LineCoding:          coding,
		SetControlLineState: consumer,
	}
	if _, code := c.Control(
		usb.Setup{RequestType: 0x21, Request: 0x22, Value: 3, Index: 6},
		nil,
	); code != usb.OK || !dtr ||
		!rts {
		t.Fatalf("control line request: %v DTR=%v RTS=%v", code, dtr, rts)
	}
	if code := c.BusReset(); code != usb.OK || dtr || rts {
		t.Fatalf(
			"bus reset did not deassert lines: %v DTR=%v RTS=%v",
			code,
			dtr,
			rts,
		)
	}
	if c.LineCoding != coding {
		t.Fatalf("bus reset changed persistent line coding: %#v", c.LineCoding)
	}
}
