package device

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestDataToggleAlternatesAndStatusIsDATA1(t *testing.T) {
	e, _ := newTestEngine(t)
	if _, c := e.Setup(
		usb.Setup{
			RequestType: 0x80,
			Request:     6,
			Value:       uint16(usb.DescriptorDevice) << 8,
			Length:      18,
		},
		0,
	); c != usb.OK {
		t.Fatal(c)
	}
	want := []bool{true, false, true, true}
	for i, w := range want {
		p, c := e.Next(uint64(i))
		if c != usb.OK {
			t.Fatal(c)
		}
		if p.Data1 != w {
			t.Fatalf("packet %d DATA1=%v want %v", i, p.Data1, w)
		}
		actual := len(p.Data)
		if p.Stage == StatusStageOUT && actual != 0 {
			t.Fatal("status packet has data")
		}
		if c = completeNative(e, p.Token, actual, uint64(i+1)); c != usb.OK {
			t.Fatal(c)
		}
	}
	if e.Snapshot().Stage != Idle {
		t.Fatalf("status did not complete: %+v", e.Snapshot())
	}
}

func TestInitRequiresDisconnectAndCanReinitializeQuiescently(t *testing.T) {
	e, h := newTestEngine(t)
	if _, c := e.Setup(
		usb.Setup{
			RequestType: 0x80,
			Request:     6,
			Value:       uint16(usb.DescriptorDevice) << 8,
			Length:      18,
		},
		0,
	); c != usb.OK {
		t.Fatal(c)
	}
	if c := e.Init(engineImage(), engineHandler{}, h, e.mem); c != usb.Busy {
		t.Fatalf("live-stage Init=%v", c)
	}
	if c := e.Disconnect(1); c != usb.OK {
		t.Fatal(c)
	}
	old := e.Snapshot().Epoch
	if c := e.Init(engineImage(), engineHandler{}, h, e.mem); c != usb.OK {
		t.Fatal(c)
	}
	if e.Snapshot().Epoch <= old {
		t.Fatal("reinitialization did not advance epoch")
	}
}
