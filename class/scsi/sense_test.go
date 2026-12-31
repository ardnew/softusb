package scsi

import (
	"testing"

	"github.com/ardnew/softusb/class/bot"
)

func TestSenseIsolatedByLUN(t *testing.T) {
	first, err := NewMemoryMedia(make([]byte, 512), DefaultBlockSize)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewMemoryMedia(make([]byte, 512), DefaultBlockSize)
	if err != nil {
		t.Fatal(err)
	}
	d := testDevice(t, first, second)

	if status := runNoData(t, d, 0, []byte{0xff}); status != bot.Failed {
		t.Fatalf("LUN 0 unsupported opcode status=%v", status)
	}
	if status := runNoData(
		t,
		d,
		1,
		[]byte{opTestUnitReady, 1, 0, 0, 0, 0},
	); status != bot.Failed {
		t.Fatalf("LUN 1 invalid CDB status=%v", status)
	}
	lun0 := requestSense(t, d, 0)
	lun1 := requestSense(t, d, 1)
	if lun0[2] != illegalRequest || lun0[12] != ascInvalidOpcode {
		t.Fatalf("LUN 0 sense was replaced: % x", lun0)
	}
	if lun1[2] != illegalRequest || lun1[12] != ascInvalidFieldCDB {
		t.Fatalf("LUN 1 sense was not isolated: % x", lun1)
	}
}
