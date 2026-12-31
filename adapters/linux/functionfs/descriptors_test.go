package functionfs

import (
	"encoding/binary"
	"reflect"
	"testing"

	"github.com/ardnew/softusb/usb"
)

func testConfig(
	class, stringIndex uint8,
	endpointAttr uint8,
	endpointAddress uint8,
) []byte {
	interval := uint8(0)
	if endpointAttr == 1 {
		interval = 1
	}
	return []byte{
		9, 2, 25, 0, 1, 1, stringIndex, 0x80, 50,
		9, 4, 0, 0, 1, class, 0, 0, stringIndex,
		7, 5, endpointAddress, endpointAttr, 64, 0, interval,
	}
}

func TestCompileEncodesFunctionFSV2AndStrings(t *testing.T) {
	fs := testConfig(0xff, 1, 2, 0x81)
	hs := testConfig(0xff, 1, 2, 0x81)
	hs[22], hs[23] = 0, 2
	set := DescriptorSet{
		FullSpeed: fs,
		HighSpeed: hs,
		Languages: []Language{
			{ID: 0x0409, Strings: []string{"device"}},
			{ID: 0x0411, Strings: []string{"機器"}},
		},
		RequiredControl: usb.DelayNoDataStatus,
	}
	image, c := Compile(set)
	if c != usb.OK {
		t.Fatalf("Compile: %v", c)
	}
	if got := image.DescriptorBytes; binary.LittleEndian.Uint32(
		got[:4],
	) != descMagicV2 ||
		binary.LittleEndian.Uint32(got[4:8]) != uint32(len(got)) ||
		binary.LittleEndian.Uint32(got[8:12]) != flagFullSpeed|flagHighSpeed {
		t.Fatalf("bad FunctionFS v2 header: %x", got[:12])
	}
	if binary.LittleEndian.Uint32(image.DescriptorBytes[12:16]) != 2 ||
		binary.LittleEndian.Uint32(image.DescriptorBytes[16:20]) != 2 {
		t.Fatalf(
			"descriptor counts include wrong entries: %x",
			image.DescriptorBytes[:20],
		)
	}
	if !reflect.DeepEqual(image.DescriptorBytes[20:36], fs[9:]) ||
		!reflect.DeepEqual(image.DescriptorBytes[36:], hs[9:]) {
		t.Fatalf(
			"configuration header was not stripped or stream reordered: %x",
			image.DescriptorBytes[20:],
		)
	}
	if binary.LittleEndian.Uint32(image.StringBytes[:4]) != stringsMagic ||
		binary.LittleEndian.Uint32(
			image.StringBytes[4:8],
		) != uint32(
			len(image.StringBytes),
		) ||
		binary.LittleEndian.Uint32(image.StringBytes[8:12]) != 1 ||
		binary.LittleEndian.Uint32(image.StringBytes[12:16]) != 2 {
		t.Fatalf("bad FunctionFS strings header: %x", image.StringBytes[:16])
	}
	if string(image.StringBytes[16:]) != "\x09\x04device\x00\x11\x04機器\x00" {
		t.Fatalf("bad language string tables: %q", image.StringBytes[16:])
	}
	if image.Interfaces != 1 || len(image.Endpoints) != 1 ||
		image.Endpoints[0].Interface != 0 ||
		image.Endpoints[0].FullSpeed.Address != 0x81 ||
		image.Endpoints[0].HighSpeed.Address != 0x81 {
		t.Fatalf("bad topology: %+v", image)
	}
	fs[0] = 0
	hs[19] = 0
	set.Languages[0].Strings[0] = "changed"
	if image.DescriptorBytes[20] != 9 || image.DescriptorBytes[29] != 7 ||
		string(image.StringBytes[18:25]) != "device\x00" {
		t.Fatal("compiled image aliases caller input")
	}
}

func TestCompileAcceptsFullSpeedOnlyAndNoStrings(t *testing.T) {
	image, c := Compile(DescriptorSet{FullSpeed: testConfig(0xff, 0, 2, 0x01)})
	if c != usb.OK {
		t.Fatalf("Compile: %v", c)
	}
	if binary.LittleEndian.Uint32(
		image.DescriptorBytes[8:12],
	) != flagFullSpeed ||
		len(image.StringBytes) != 16 ||
		binary.LittleEndian.Uint32(image.StringBytes[:4]) != stringsMagic ||
		binary.LittleEndian.Uint32(image.StringBytes[8:12]) != 0 ||
		binary.LittleEndian.Uint32(image.StringBytes[12:16]) != 0 {
		t.Fatalf("unexpected optional-speed/string encoding: %+v", image)
	}
	if image.Endpoints[0].HighSpeed != (usb.EndpointDescriptor{}) {
		t.Fatalf("unexpected high-speed endpoint: %+v", image.Endpoints[0])
	}
}

func TestCompileRejectsUnsupportedFunctionFSTopologies(t *testing.T) {
	base := testConfig(0xff, 0, 2, 0x81)
	alt := append(append([]byte(nil), base...), 9, 4, 0, 1, 0, 0xff, 0, 0, 0)
	alt[2] = byte(len(alt))
	iso := testConfig(0xff, 0, 1, 0x81)
	cases := []struct {
		name    string
		config  []byte
		control usb.ControlCommit
		want    usb.Code
	}{
		{"alternate", alt, 0, usb.Unsupported},
		{"isochronous", iso, 0, usb.Malformed},
		{
			"IAD",
			[]byte{
				9,
				2,
				33,
				0,
				1,
				1,
				0,
				0x80,
				50,
				8,
				11,
				0,
				1,
				0,
				0,
				0,
				0,
				9,
				4,
				0,
				0,
				1,
				0xff,
				0,
				0,
				0,
				7,
				5,
				0x81,
				2,
				64,
				0,
				0,
			},
			0,
			usb.Unsupported,
		},
		{
			"CDC extension",
			[]byte{
				9,
				2,
				21,
				0,
				1,
				1,
				0,
				0x80,
				50,
				9,
				4,
				0,
				0,
				0,
				0xff,
				0,
				0,
				0,
				3,
				0x24,
				1,
			},
			0,
			usb.Unsupported,
		},
		{
			"rejected control contract",
			base,
			usb.RejectOUTBeforeStatus,
			usb.Unsupported,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got, c := Compile(
				DescriptorSet{
					FullSpeed:       tt.config,
					RequiredControl: tt.control,
				},
			)
			if got != nil || c != tt.want {
				t.Fatalf("Compile = (%v, %v), want (nil, %v)", got, c, tt.want)
			}
		})
	}
}

func TestCompileRequiresMatchedSpeedTopologyAndValidReferences(t *testing.T) {
	fs, hs := testConfig(0xff, 1, 2, 0x81), testConfig(0xff, 1, 3, 0x81)
	if _, c := Compile(
		DescriptorSet{
			FullSpeed: fs,
			HighSpeed: hs,
			Languages: []Language{{ID: 0x409, Strings: []string{"x"}}},
		},
	); c != usb.Malformed {
		t.Fatalf("mismatched endpoint type accepted: %v", c)
	}
	if _, c := Compile(
		DescriptorSet{
			FullSpeed: testConfig(0xff, 2, 2, 0x81),
			Languages: []Language{{ID: 0x409, Strings: []string{"x"}}},
		},
	); c != usb.Malformed {
		t.Fatalf("out-of-range string reference accepted: %v", c)
	}
	if _, c := Compile(
		DescriptorSet{
			FullSpeed: testConfig(0xff, 0, 2, 0x81),
			Languages: []Language{{ID: 0x409, Strings: []string{"unused"}}},
		},
	); c != usb.Malformed {
		t.Fatalf("unreferenced language table accepted: %v", c)
	}
	if _, c := Compile(
		DescriptorSet{
			FullSpeed: testConfig(0xff, 0, 2, 0x81),
			HighSpeed: testConfig(0xff, 0, 2, 0x82),
		},
	); c != usb.Malformed {
		t.Fatalf("different endpoint address accepted: %v", c)
	}
}

func TestCompileRejectsInvalidLanguageTables(t *testing.T) {
	config := testConfig(0xff, 1, 2, 0x81)
	cases := []struct {
		name      string
		languages []Language
	}{
		{"zero LANGID", []Language{{ID: 0, Strings: []string{"x"}}}},
		{
			"duplicate LANGID",
			[]Language{
				{ID: 0x0409, Strings: []string{"x"}},
				{ID: 0x0409, Strings: []string{"y"}},
			},
		},
		{"wrong string count", []Language{{ID: 0x0409, Strings: nil}}},
		{
			"invalid UTF-8",
			[]Language{{ID: 0x0409, Strings: []string{string([]byte{0xff})}}},
		},
		{"embedded NUL", []Language{{ID: 0x0409, Strings: []string{"x\x00y"}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, c := Compile(
				DescriptorSet{FullSpeed: config, Languages: tc.languages},
			); c != usb.Malformed {
				t.Fatalf("invalid language table accepted: %v", c)
			}
		})
	}
}

func TestCompileSupportsHIDDescriptor(t *testing.T) {
	cfg := []byte{
		9,
		2,
		34,
		0,
		1,
		1,
		0,
		0x80,
		50,
		9,
		4,
		0,
		0,
		1,
		3,
		0,
		0,
		0,
		9,
		0x21,
		0x11,
		0x01,
		0,
		1,
		0x22,
		0x34,
		0x12,
		7,
		5,
		0x81,
		3,
		8,
		0,
		10,
	}
	image, c := Compile(DescriptorSet{FullSpeed: cfg})
	if c != usb.OK || image == nil {
		t.Fatalf("HID Compile = (%v, %v)", image, c)
	}
	bad := append([]byte(nil), cfg...)
	bad[18] = 8
	if _, c := Compile(DescriptorSet{FullSpeed: bad}); c == usb.OK {
		t.Fatal("malformed HID descriptor accepted")
	}
}
