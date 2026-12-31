package device

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestExactPacketMultipleShortReplyUsesZLP(t *testing.T) {
	e, _ := newTestEngine(t)
	e.setup = usb.Setup{RequestType: 0x80, Request: 6, Length: 24}
	e.response = e.mem.Reply[:16]
	e.beginIN(0)
	for i := 0; i < 2; i++ {
		p, c := e.Next(uint64(i))
		if c != usb.OK || len(p.Data) != 8 {
			t.Fatalf("packet %d: %d %v", i, len(p.Data), c)
		}
		if c = completeNative(
			e,
			p.Token,
			len(p.Data),
			uint64(i+1),
		); c != usb.OK {
			t.Fatal(c)
		}
	}
	p, c := e.Next(3)
	if c != usb.OK || p.Stage != DataStageIN || len(p.Data) != 0 {
		t.Fatalf("missing ZLP: %+v %v", p, c)
	}
	if c = completeNative(
		e,
		p.Token,
		0,
		4,
	); c != usb.OK ||
		e.Snapshot().Stage != StatusStageOUT {
		t.Fatalf("ZLP completion: %v %v", c, e.Snapshot().Stage)
	}
}
