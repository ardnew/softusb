package usb

import "testing"

func TestPeriodicIntervalUsesSpeedAndTransferUnits(t *testing.T) {
	for _, tc := range []struct {
		speed    Speed
		transfer TransferType
		interval uint8
		micros   uint32
		code     Code
	}{
		{Low, Interrupt, 9, 0, Malformed},
		{Low, Interrupt, 10, 10000, OK},
		{Low, Isochronous, 1, 0, Unsupported},
		{Full, Interrupt, 0, 0, Malformed},
		{Full, Interrupt, 4, 4000, OK},
		{Full, Interrupt, 255, 255000, OK},
		{Full, Isochronous, 4, 8000, OK},
		{Full, Isochronous, 16, 32768000, OK},
		{Full, Isochronous, 17, 0, Malformed},
		{High, Interrupt, 4, 1000, OK},
		{High, Isochronous, 1, 125, OK},
		{High, Isochronous, 16, 4096000, OK},
		{High, Interrupt, 0, 0, Malformed},
		{High, Isochronous, 17, 0, Malformed},
		{High, Bulk, 1, 0, Unsupported},
		{0, Interrupt, 1, 0, Unsupported},
	} {
		got, c := PeriodicInterval(tc.speed, tc.transfer, tc.interval)
		if got != tc.micros || c != tc.code {
			t.Fatalf("speed=%v type=%v interval=%v: got %d/%v, want %d/%v",
				tc.speed, tc.transfer, tc.interval, got, c, tc.micros, tc.code)
		}
	}
}
