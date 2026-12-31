package internal

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestIOReturnClassificationPreservesNativeFailureKinds(t *testing.T) {
	cases := []struct {
		native uint32
		want   usb.Code
	}{
		{0, usb.OK},
		{0xe00002eb, usb.Cancelled},
		{0xe00002c0, usb.Disconnected},
		{0xe00002d9, usb.Disconnected},
		{0xe00002d6, usb.TimedOut},
		{0xe0004051, usb.TimedOut},
		{0xe000404f, usb.Stall},
		{0xe00002bd, usb.Exhausted},
		{0xe00002ec, usb.Exhausted},
		{0xe00002d5, usb.Busy},
		{
			12,
			usb.IOFailure,
		}, // CI message status, not a documented frame IOReturn.
		{0xffffffff, usb.IOFailure},
	}
	for _, tc := range cases {
		if got := NativeStatus(int32(tc.native)); got != tc.want {
			t.Errorf("IOReturn %#x: got %v, want %v", tc.native, got, tc.want)
		}
	}
}
