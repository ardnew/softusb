package scsi

import (
	"bytes"
	"testing"

	"github.com/ardnew/softusb/class/bot"
	"github.com/ardnew/softusb/usb"
)

func TestAbortPreservesWritesAndSkipsPendingSync(t *testing.T) {
	media := &countingMedia{
		data:     make([]byte, 512),
		geometry: Geometry{BlockSize: 512, Blocks: 1},
		writable: true,
	}
	d := testDevice(t, media)
	payload := bytes.Repeat([]byte{0x5a}, 512)
	plan, code := d.Prepare(0, cdbReadWrite(opWrite10, 0, 1))
	if code != usb.OK || plan.Direction != bot.DataOut || plan.Bytes != 512 {
		t.Fatalf("WRITE(10) plan=%+v code=%v", plan, code)
	}
	if n, code := d.Write(payload); code != usb.OK || n != len(payload) {
		t.Fatalf("WRITE(10) n=%d code=%v", n, code)
	}
	if code := d.Abort(); code != usb.OK {
		t.Fatalf("Abort WRITE(10): %v", code)
	}
	if !bytes.Equal(media.data, payload) {
		t.Fatal("Abort rolled back completed media writes")
	}

	if plan, code = d.Prepare(
		0,
		makeCDB10(opSynchronizeCache10),
	); code != usb.OK || plan.Direction != bot.DataNone ||
		plan.Bytes != 0 {
		t.Fatalf("SYNCHRONIZE CACHE(10) plan=%+v code=%v", plan, code)
	}
	if code := d.Abort(); code != usb.OK {
		t.Fatalf("Abort SYNCHRONIZE CACHE(10): %v", code)
	}
	if media.syncs != 0 {
		t.Fatalf("Abort committed %d pending syncs", media.syncs)
	}
}
