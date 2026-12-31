package windows

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestIsochronousFrameAdmission(t *testing.T) {
	cases := []struct {
		name     string
		speed    usb.Speed
		interval byte
		count    int
		last     uint32
		want     usb.Code
	}{
		{"full", usb.Full, 1, 3, 64, usb.OK},
		{"full-unsupported-period", usb.Full, 2, 3, 64, usb.Unsupported},
		{"high-microframes", usb.High, 1, 8, 64, usb.OK},
		{"high-incomplete-frame", usb.High, 1, 7, 64, usb.Malformed},
		{"high-two-microframe-period", usb.High, 2, 4, 64, usb.OK},
		{"high-four-microframe-period", usb.High, 3, 2, 64, usb.OK},
		{"high-frame-period", usb.High, 4, 1, 64, usb.OK},
		{"high-unsupported-period", usb.High, 5, 1, 64, usb.Unsupported},
		{"nonuniform-packet", usb.High, 1, 8, 63, usb.Malformed},
		{"too-many-full-speed-packets", usb.Full, 1, 256, 64, usb.Malformed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lengths := make([]uint32, tc.count)
			for i := range lengths {
				lengths[i] = 64
			}
			lengths[len(lengths)-1] = tc.last
			total := (tc.count-1)*64 + int(tc.last)
			if got := validateIsoSchedule(
				tc.speed,
				tc.interval,
				64,
				lengths,
				total,
			); got != tc.want {
				t.Fatalf("admission: %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDocumentedMissedIsoServiceStatuses(t *testing.T) {
	for _, status := range []uint32{0xc0020000, 0xc0040000, 0xc0050000} {
		if got := usbdCode(status); got != usb.MissedService {
			t.Errorf("USBD status %#x: %v, want missed service", status, got)
		}
	}
	for _, status := range []uint32{0xc000000f, 0xc0000b00} {
		if got := usbdCode(status); got != usb.IOFailure {
			t.Errorf(
				"unclassified USBD status %#x: %v, want I/O failure",
				status,
				got,
			)
		}
	}
	if got := usbdCode(0xc0010000); got != usb.Cancelled {
		t.Fatalf("canceled status: %v", got)
	}
}

func TestIsoAdmissionRejectsPayloadGeometryMismatch(t *testing.T) {
	lengths := []uint32{64, 64, 64, 64, 64, 64, 64, 64}
	if got := validateIsoSchedule(
		usb.High,
		1,
		64,
		lengths,
		511,
	); got != usb.Malformed {
		t.Fatalf("short payload admission=%v, want malformed", got)
	}
	if got := validateIsoSchedule(
		usb.High,
		1,
		0,
		lengths,
		512,
	); got != usb.Malformed {
		t.Fatalf("zero packet limit admission=%v, want malformed", got)
	}
}
