package device

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestStatusFailureDoesNotApplyAddressOrUndoOrdinaryConfiguration(
	t *testing.T,
) {
	e, h := newActionEngine(t)
	if _, c := e.Setup(
		usb.Setup{RequestType: 0x80, Request: 5, Value: 9},
		0,
	); c != usb.OK {
		t.Fatal(c)
	}
	p, c := e.Next(0)
	if c != usb.OK {
		t.Fatal(c)
	}
	if c = e.Complete(
		p.Token,
		usb.IOFailure,
		0,
		1,
	); c != usb.IOFailure || h.address != 0 ||
		e.Snapshot().Address != 0 {
		t.Fatal("SET_ADDRESS applied without successful Status")
	}
	addressDevice(t, e, 100)
	if _, c = e.Setup(
		usb.Setup{RequestType: 0, Request: 9, Value: 1},
		3000,
	); c != usb.OK {
		t.Fatal(c)
	}
	p, c = e.Next(3000)
	if c != usb.OK {
		t.Fatal(c)
	}
	if e.Snapshot().Configuration != 1 {
		t.Fatal("configuration was not installed before Status")
	}
	if c = e.Complete(
		p.Token,
		usb.IOFailure,
		0,
		3001,
	); c != usb.IOFailure ||
		e.Snapshot().Configuration != 1 {
		t.Fatal("ordinary configuration was incorrectly rolled back")
	}
}

func TestChapterNineInvalidRequestMatrixStalls(t *testing.T) {
	requests := []usb.Setup{
		{
			RequestType: 0,
			Request:     6,
			Value:       uint16(usb.DescriptorDevice) << 8,
			Length:      18,
		},
		{RequestType: 0x80, Request: 7, Length: 1},
		{RequestType: 0x80, Request: 8, Length: 1},
		{RequestType: 0x80, Request: 9, Value: 1},
		{RequestType: 0x81, Request: 10, Length: 1},
		{RequestType: 1, Request: 11},
		{RequestType: 0x82, Request: 12, Index: 0x81, Length: 2},
		{RequestType: 0x80, Request: 0, Length: 1},
		{
			RequestType: 0x80,
			Request:     6,
			Value:       uint16(usb.DescriptorDevice) << 8,
			Index:       1,
			Length:      18,
		},
	}
	for _, s := range requests {
		e, _ := newTestEngine(t)
		if _, c := e.Setup(s, 0); c == usb.OK || e.Snapshot().Stage != Stalled {
			t.Errorf(
				"accepted invalid setup %+v: %v, %v",
				s,
				c,
				e.Snapshot().Stage,
			)
		}
	}
}
