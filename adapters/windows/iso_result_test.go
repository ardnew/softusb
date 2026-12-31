package windows

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestIsoPacketCopybackKeepsOffsetsAndIndependentOutcomes(t *testing.T) {
	source := []byte{1, 2, 0, 0, 5, 6, 7, 8}
	destination := []byte{9, 9, 9, 9, 9, 9, 9, 9}
	native := []usbdIsoPacketDescriptor{
		{Offset: 0, Length: 2, Status: 0xc0000004},
		{Offset: 4, Length: 4},
	}
	packets := make([]usb.PacketResult, 2)
	result, code := collectIsoPackets(
		destination,
		source,
		native,
		[]uint32{4, 4},
		packets,
		usb.Result{},
	)
	if code != usb.OK || result.Status != usb.Stall || result.Bytes != 6 ||
		result.Cause != 0xc0000004 {
		t.Fatalf("result=%+v code=%v", result, code)
	}
	if packets[0].Status != usb.Stall || packets[0].Bytes != 2 ||
		packets[1].Status != usb.OK ||
		packets[1].Bytes != 4 {
		t.Fatalf("independent packets=%+v", packets)
	}
	want := []byte{1, 2, 9, 9, 5, 6, 7, 8}
	for i := range want {
		if destination[i] != want[i] {
			t.Fatalf("copyback=%v, want %v", destination, want)
		}
	}
}

func TestIsoMalformedNativeOffsetCannotCopyUnrelatedBytes(t *testing.T) {
	destination := []byte{9, 9, 9, 9}
	native := []usbdIsoPacketDescriptor{{Offset: 1, Length: 4}}
	result, code := collectIsoPackets(
		destination,
		[]byte{1, 2, 3, 4},
		native,
		[]uint32{4},
		make([]usb.PacketResult, 1),
		usb.Result{},
	)
	if code != usb.OK || result.Status != usb.AdapterFault ||
		result.Bytes != 0 {
		t.Fatalf("result=%+v code=%v", result, code)
	}
	for _, b := range destination {
		if b != 9 {
			t.Fatalf("malformed copyback=%v", destination)
		}
	}
}

func TestIsoMissedServiceResultsPreserveNativeCause(t *testing.T) {
	for _, status := range []uint32{0xc0020000, 0xc0040000, 0xc0050000} {
		destination := []byte{9, 9, 9, 9}
		packets := make([]usb.PacketResult, 1)
		result, code := collectIsoPackets(
			destination,
			[]byte{1, 2, 3, 4},
			[]usbdIsoPacketDescriptor{{Offset: 0, Status: status}},
			[]uint32{4},
			packets,
			usb.Result{},
		)
		if code != usb.OK || result.Status != usb.MissedService ||
			result.Cause != int64(status) || result.Bytes != 0 {
			t.Fatalf("status %#x result=%+v code=%v", status, result, code)
		}
		if packets[0].Status != usb.MissedService ||
			packets[0].Cause != int64(status) {
			t.Fatalf("status %#x packet=%+v", status, packets[0])
		}
	}

	const unknown = uint32(0xc0000b00)
	packets := make([]usb.PacketResult, 1)
	result, code := collectIsoPackets(
		make([]byte, 4),
		make([]byte, 4),
		[]usbdIsoPacketDescriptor{{Offset: 0, Status: unknown}},
		[]uint32{4},
		packets,
		usb.Result{},
	)
	if code != usb.OK || result.Status != usb.IOFailure ||
		result.Cause != int64(unknown) || packets[0].Cause != int64(unknown) {
		t.Fatalf(
			"unknown status result=%+v packet=%+v code=%v",
			result,
			packets[0],
			code,
		)
	}
}
