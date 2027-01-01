package internal

import (
	"reflect"
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestDescriptorSetups(t *testing.T) {
	if got, want := DeviceDescriptorSetup(), (usb.Setup{
		RequestType: 0x80, Request: 6, Value: 0x0100, Length: 18,
	}); got != want {
		t.Fatalf("DeviceDescriptorSetup() = %#v, want %#v", got, want)
	}
	if got, want := ConfigHeaderSetup(3), (usb.Setup{
		RequestType: 0x80, Request: 6, Value: 0x0203, Length: 9,
	}); got != want {
		t.Fatalf("ConfigHeaderSetup() = %#v, want %#v", got, want)
	}
	if got, want := ConfigFullSetup(3, 42), (usb.Setup{
		RequestType: 0x80, Request: 6, Value: 0x0203, Length: 42,
	}); got != want {
		t.Fatalf("ConfigFullSetup() = %#v, want %#v", got, want)
	}
}

func TestParseConfigTotalLength(t *testing.T) {
	header := []byte{9, usb.DescriptorConfiguration, 42, 0, 2, 1, 0, 0x80, 50}
	if got, code := ParseConfigTotalLength(header); got != 42 || code != usb.OK {
		t.Fatalf("ParseConfigTotalLength() = (%d, %v), want (42, OK)", got, code)
	}
	if _, code := ParseConfigTotalLength(header[:8]); code != usb.ShortBuffer {
		t.Fatalf("short header code = %v, want ShortBuffer", code)
	}
	header[1] = usb.DescriptorDevice
	if _, code := ParseConfigTotalLength(header); code != usb.Malformed {
		t.Fatalf("wrong descriptor type code = %v, want Malformed", code)
	}
}

func TestSplitIsoPacketLengths(t *testing.T) {
	if got, code := SplitIsoPacketLengths(0, 3, 4, 3); code != usb.OK ||
		!reflect.DeepEqual(got, []int{0, 0, 0}) {
		t.Fatalf("zero-byte split = (%v, %v), want ([0 0 0], OK)", got, code)
	}
	maxInt := int(^uint(0) >> 1)
	if got, code := SplitIsoPacketLengths(maxInt, 1, maxInt, 1); code != usb.OK ||
		!reflect.DeepEqual(got, []int{maxInt}) {
		t.Fatalf("max-int split = (%v, %v), want ([max-int], OK)", got, code)
	}
	if got, code := SplitIsoPacketLengths(maxInt, 2, maxInt/2, 2); got != nil || code != usb.Malformed {
		t.Fatalf("overflowing capacity split = (%v, %v), want (nil, Malformed)", got, code)
	}
	got, code := SplitIsoPacketLengths(10, 3, 4, 3)
	if code != usb.OK || !reflect.DeepEqual(got, []int{4, 3, 3}) {
		t.Fatalf("SplitIsoPacketLengths() = (%v, %v), want ([4 3 3], OK)", got, code)
	}
	for _, args := range [][4]int{
		{-1, 1, 4, 1}, {1, 0, 4, 1}, {1, 1, 0, 1}, {1, 1, 4, -1}, {9, 2, 4, 2},
	} {
		if got, code := SplitIsoPacketLengths(args[0], args[1], args[2], args[3]); got != nil || code != usb.Malformed {
			t.Errorf("SplitIsoPacketLengths(%v) = (%v, %v), want (nil, Malformed)", args, got, code)
		}
	}
	if got, code := SplitIsoPacketLengths(1, 2, 4, 1); got != nil || code != usb.Exhausted {
		t.Fatalf("packet-limit result = (%v, %v), want (nil, Exhausted)", got, code)
	}
}
