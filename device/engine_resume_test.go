package device

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestResumeRecoveryPreservesRemainingControlProcessingTime(t *testing.T) {
	e, h := newTestEngine(t)
	if _, code := e.Setup(usb.Setup{Request: 5, Value: 7}, 0); code != usb.OK {
		t.Fatal(code)
	}
	if code := e.SetSuspended(true, 49999); code != usb.OK {
		t.Fatal(code)
	}
	if code := e.SetSuspended(false, 1049999); code != usb.OK {
		t.Fatal(code)
	}
	if _, code := e.Next(1059998); code != usb.Busy {
		t.Fatalf("packet before resume recovery: %v", code)
	}
	packet, code := e.Next(1059999)
	if code != usb.OK {
		t.Fatal(code)
	}
	if code = e.Ready(packet.Token, 1060000); code != usb.OK {
		t.Fatalf("recovery consumed remaining processing time: %v", code)
	}
	if code = e.Complete(
		packet.Token,
		usb.OK,
		0,
		1060001,
	); code != usb.OK ||
		h.address != 7 {
		t.Fatal(code, h.address)
	}
}

func TestResuspendDoesNotCountOverlappingRecoveryTwice(t *testing.T) {
	e, _ := newTestEngine(t)
	if _, code := e.Setup(usb.Setup{Request: 5, Value: 7}, 0); code != usb.OK {
		t.Fatal(code)
	}
	for _, change := range []struct {
		suspended bool
		now       uint64
	}{{true, 100}, {false, 200}, {true, 300}, {false, 1000}} {
		if code := e.SetSuspended(
			change.suspended,
			change.now,
		); code != usb.OK {
			t.Fatal(code)
		}
	}
	packet, code := e.Next(11000)
	if code != usb.OK {
		t.Fatal(code)
	}
	if code = e.Ready(packet.Token, 60901); code != usb.TimedOut {
		t.Fatalf("overlapping recovery extended processing budget: %v", code)
	}
}
