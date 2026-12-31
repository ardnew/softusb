package functionfs

import (
	"strings"
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestContainerConfigurationStringDoesNotEnterFunctionNamespace(
	t *testing.T,
) {
	config := testConfig(0xff, 0, 2, 0x81)
	config[6] = 7
	image, c := Compile(DescriptorSet{FullSpeed: config})
	if c != usb.OK {
		t.Fatal(c)
	}
	if len(image.StringBytes) != 16 {
		t.Fatal("exported a configfs-owned configuration string")
	}
}

func TestFunctionStringWireCapacity(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		want        usb.Code
	}{
		{"BMP boundary", strings.Repeat("\u754c", 126), usb.OK},
		{"BMP overflow", strings.Repeat("\u754c", 127), usb.Malformed},
		{"supplementary boundary", strings.Repeat("\U00010000", 63), usb.OK},
		{"supplementary overflow", strings.Repeat("\U00010000", 64), usb.Malformed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, c := Compile(DescriptorSet{
				FullSpeed: testConfig(0xff, 1, 2, 0x81),
				Languages: []Language{
					{ID: 0x0409, Strings: []string{tc.value}},
				},
			})
			if c != tc.want {
				t.Fatalf("Compile returned %v, want %v", c, tc.want)
			}
		})
	}
}
