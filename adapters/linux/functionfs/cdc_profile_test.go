package functionfs

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestCompileRejectsCDCProfileUnsupportedByFunctionFS(t *testing.T) {
	fs := []byte{
		9,
		2,
		75,
		0,
		2,
		1,
		0,
		0x80,
		50,
		8,
		0x0b,
		0,
		2,
		2,
		2,
		1,
		0,
		9,
		4,
		0,
		0,
		1,
		2,
		2,
		1,
		0,
		5,
		0x24,
		0,
		0x10,
		1,
		4,
		0x24,
		2,
		2,
		5,
		0x24,
		1,
		0,
		1,
		5,
		0x24,
		6,
		0,
		1,
		7,
		5,
		0x81,
		3,
		8,
		0,
		16,
		9,
		4,
		1,
		0,
		2,
		0x0a,
		0,
		0,
		0,
		7,
		5,
		2,
		2,
		64,
		0,
		0,
		7,
		5,
		0x82,
		2,
		64,
		0,
		0,
	}
	if code := usb.ValidateGeneratedConfig(fs, usb.Full); code != usb.OK {
		t.Fatalf("generated configuration rejected: %v", code)
	}
	image, code := Compile(DescriptorSet{FullSpeed: fs})
	if code != usb.Unsupported || image != nil {
		t.Fatalf("CDC profile falsely admitted: image=%v code=%v", image, code)
	}
}
