package class

import (
	"bytes"
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestCDCNotificationTransitions(t *testing.T) {
	acm := CDCACM{ControlInterface: 6}
	state := CDCSerialStateReceiveCarrier | CDCSerialStateRing
	if code := acm.SetSerialState(state); code != usb.OK {
		t.Fatal(code)
	}
	var notification [10]byte
	if n, ready, code := acm.NextNotification(
		notification[:9],
	); n != 0 || ready ||
		code != usb.ShortBuffer {
		t.Fatalf("short notification n=%d ready=%v code=%v", n, ready, code)
	}
	if acm.SerialState() != state {
		t.Fatal("short buffer consumed state transition")
	}
	n, ready, code := acm.NextNotification(notification[:])
	want := []byte{0xa1, 0x20, 0, 0, 6, 0, 2, 0, 9, 0}
	if code != usb.OK || !ready || n != 10 ||
		!bytes.Equal(notification[:], want) {
		t.Fatalf(
			"notification=%v n=%d ready=%v code=%v",
			notification,
			n,
			ready,
			code,
		)
	}
	if acm.SerialState() != CDCSerialStateReceiveCarrier {
		t.Fatalf("transient event bits not consumed: %#x", acm.SerialState())
	}
	if _, ready, code = acm.NextNotification(
		notification[:],
	); code != usb.OK ||
		ready {
		t.Fatalf("unchanged state notification ready=%v code=%v", ready, code)
	}
	if code = acm.SetSerialState(
		CDCSerialStateReceiveCarrier | CDCSerialStateOverrun,
	); code != usb.OK {
		t.Fatal(code)
	}
	if _, ready, code = acm.NextNotification(
		notification[:],
	); code != usb.OK || !ready ||
		notification[8] != 0x41 {
		t.Fatalf(
			"next event ready=%v code=%v notification=%v",
			ready,
			code,
			notification,
		)
	}
	if code = acm.SetSerialState(1 << 7); code != usb.Malformed {
		t.Fatalf("reserved serial-state bit accepted: %v", code)
	}
}
