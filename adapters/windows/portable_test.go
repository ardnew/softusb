package windows

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestGUIDRoundTrip(t *testing.T) {
	want := "a5dcbf10-6530-11d2-901f-00c04fb951ed"
	g, err := ParseGUID(want)
	if err != nil {
		t.Fatal(err)
	}
	if got := g.String(); got != want {
		t.Fatalf("got %s want %s", got, want)
	}
	if _, err := ParseGUID("a5dcbf10-6530-11d2-901f-00c04fb951e"); err == nil {
		t.Fatal("accepted short GUID")
	}
}

func TestWin32TransferErrorMapping(t *testing.T) {
	tests := []struct {
		raw  uint32
		want usb.Code
	}{
		{0, usb.OK},
		{errorGenFailure, usb.IOFailure},
		{errorOperationAborted, usb.Cancelled},
		{errorRequestAborted, usb.Cancelled},
		{errorSemTimeout, usb.TimedOut},
		{errorTimeout, usb.TimedOut},
		{errorDeviceNotConnected, usb.Disconnected},
		{0xfedcba98, usb.IOFailure},
	}
	for _, tc := range tests {
		if got := win32Code(tc.raw); got != tc.want {
			t.Errorf("win32Code(%d)=%v want %v", tc.raw, got, tc.want)
		}
	}
}
