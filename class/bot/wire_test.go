package bot

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestExternalCBWLayoutAndReservedFields(t *testing.T) {
	wire := []byte{
		0x55, 0x53, 0x42, 0x43, 0x78, 0x56, 0x34, 0x12,
		0, 2, 0, 0, 0x80, 15, 10,
		0x28, 0, 0, 0, 0, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0,
	}
	command, code := DecodeCBW(wire)
	if code != usb.OK || command.Tag != 0x12345678 || command.Length != 512 ||
		command.LUN != 15 ||
		command.CDBLength != 10 ||
		command.Direction != DataIn ||
		command.CDB[5] != 1 {
		t.Fatal("external READ(10) CBW misinterpreted", command, code)
	}
	for _, field := range []int{12, 13, 14} {
		malformed := append([]byte(nil), wire...)
		switch field {
		case 12:
			malformed[field] |= 1
		case 13:
			malformed[field] |= 0x10
		case 14:
			malformed[field] = 17
		}
		if _, code = DecodeCBW(malformed); code != usb.Malformed {
			t.Fatalf("reserved/invalid field %d accepted: %v", field, code)
		}
	}
	wire[8], wire[9] = 0, 0
	command, code = DecodeCBW(wire)
	if code != usb.OK || command.Direction != DataNone {
		t.Fatal("zero-length CBW did not ignore direction bit", command, code)
	}
}

func TestExternalCSWLayout(t *testing.T) {
	wire := []byte{
		0x55,
		0x53,
		0x42,
		0x53,
		0x78,
		0x56,
		0x34,
		0x12,
		0,
		1,
		0,
		0,
		1,
	}
	result, code := DecodeCSW(wire)
	if code != usb.OK || result.Tag != 0x12345678 || result.Residue != 256 ||
		result.Status != Failed {
		t.Fatal(result, code)
	}
	wire[12] = 3
	if _, code = DecodeCSW(wire); code != usb.Malformed {
		t.Fatal("reserved CSW status accepted", code)
	}
}
