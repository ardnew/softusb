package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestParseLinuxPortPath(t *testing.T) {
	cases := []struct {
		name   string
		bus    uint16
		path   []uint8
		isRoot bool
		ok     bool
	}{
		{"usb1", 1, nil, true, true},
		{"usb12", 12, nil, true, true},
		{"1-3", 1, []uint8{3}, false, true},
		{"2-1.4.2", 2, []uint8{1, 4, 2}, false, true},
		{"1-3:1.0", 0, nil, false, false},
		{"usb0", 0, nil, false, false},
	}
	for _, tc := range cases {
		bus, path, isRoot, ok := parseLinuxPortPath(tc.name)
		if ok != tc.ok || bus != tc.bus || isRoot != tc.isRoot || !slices.Equal(path, tc.path) {
			t.Errorf("parseLinuxPortPath(%q) = (%d, %v, %v, %v), want (%d, %v, %v, %v)",
				tc.name, bus, path, isRoot, ok, tc.bus, tc.path, tc.isRoot, tc.ok)
		}
	}
}

func TestParseDarwinLocationID(t *testing.T) {
	bus, path := parseDarwinLocationID(0x14213000)
	if bus != 0x14 || !slices.Equal(path, []uint8{2, 1, 3}) {
		t.Fatalf("parseDarwinLocationID = (%#x, %v), want (0x14, [2 1 3])", bus, path)
	}
	bus, path = parseDarwinLocationID(0x02000000)
	if bus != 2 || len(path) != 0 {
		t.Fatalf("root locationID = (%d, %v), want (2, [])", bus, path)
	}
}

func TestBuildAndRenderTree(t *testing.T) {
	nodes := []Node{
		// Deliberately out of order and missing root hub on bus 2.
		{
			Bus: 1, PortPath: []uint8{3, 2}, Address: 5,
			VendorID: 0x1d50, ProductID: 0x615b, Class: 0xff,
			Speed: usb.High, Product: "Cynthion",
		},
		{
			Bus: 1, PortPath: []uint8{3}, Address: 2,
			VendorID: 0x05e3, ProductID: 0x0610, Class: 0x09,
			Speed: usb.High, IsHub: true, Product: "USB2.0 Hub",
		},
		{
			Bus: 1, Address: 1, VendorID: 0x1d6b, ProductID: 0x0002,
			Class: 0x09, Speed: usb.High, IsHub: true, IsRootHub: true,
		},
		{
			Bus: 2, PortPath: []uint8{1}, Address: 3,
			VendorID: 0x046d, ProductID: 0xc52b, Class: 0x03,
			SpeedLabel: "12M",
			Interfaces: []InterfaceInfo{{Number: 0, Class: 0x03, Driver: "usbhid"}},
		},
	}

	roots := BuildTree(nodes)
	if len(roots) != 2 {
		t.Fatalf("len(roots) = %d, want 2", len(roots))
	}
	if len(roots[0].Children) != 1 || len(roots[0].Children[0].Children) != 1 {
		t.Fatalf("unexpected bus 1 hierarchy: %+v", roots[0])
	}
	if roots[0].Children[0].Children[0].Product != "Cynthion" {
		t.Fatalf("unexpected leaf: %+v", roots[0].Children[0].Children[0])
	}

	var buf bytes.Buffer
	RenderTree(&buf, roots)
	out := buf.String()
	for _, want := range []string{
		"/:  Bus 001.Port 1: Dev 1, Class=root_hub/Hub, 480M, ID 1d6b:0002",
		"    |__ Port 003: Dev 002, Class=root_hub/Hub, 480M, ID 05e3:0610 USB2.0 Hub",
		"        |__ Port 002: Dev 005, Class=Vendor Specific, 480M, ID 1d50:615b Cynthion",
		"/:  Bus 002, Class=root_hub/Hub",
		"    |__ Port 001: Dev 003, If 0, Class=Human Interface Device, Driver=usbhid, 12M, ID 046d:c52b",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing line %q in output:\n%s", want, out)
		}
	}
}

func TestParseDeviceFilterAndFilterTree(t *testing.T) {
	f, err := ParseDeviceFilter("1d50:615b")
	if err != nil || !f.HasVendor || f.VendorID != 0x1d50 || !f.HasProduct || f.ProductID != 0x615b {
		t.Fatalf("ParseDeviceFilter(1d50:615b) = (%+v, %v)", f, err)
	}
	fVid, err := ParseDeviceFilter("0x1d50:")
	if err != nil || !fVid.HasVendor || fVid.HasProduct || fVid.VendorID != 0x1d50 {
		t.Fatalf("ParseDeviceFilter(0x1d50:) = (%+v, %v)", fVid, err)
	}
	fPid, err := ParseDeviceFilter(":615b")
	if err != nil || fPid.HasVendor || !fPid.HasProduct || fPid.ProductID != 0x615b {
		t.Fatalf("ParseDeviceFilter(:615b) = (%+v, %v)", fPid, err)
	}
	for _, bad := range []string{"1d50", ":", "zzzz:0001"} {
		if _, err := ParseDeviceFilter(bad); err == nil {
			t.Errorf("ParseDeviceFilter(%q) succeeded, want error", bad)
		}
	}

	roots := BuildTree([]Node{
		{Bus: 1, Address: 1, VendorID: 0x1d6b, ProductID: 0x0002, IsRootHub: true, IsHub: true},
		{Bus: 1, PortPath: []uint8{3}, Address: 2, VendorID: 0x05e3, ProductID: 0x0610, IsHub: true},
		{Bus: 1, PortPath: []uint8{3, 2}, Address: 5, VendorID: 0x1d50, ProductID: 0x615b, Product: "Cynthion"},
		{Bus: 2, PortPath: []uint8{1}, Address: 3, VendorID: 0x046d, ProductID: 0xc52b},
	})
	pruned := FilterTree(roots, f)
	if len(pruned) != 1 || pruned[0].Bus != 1 || len(pruned[0].Children) != 1 || len(pruned[0].Children[0].Children) != 1 {
		t.Fatalf("FilterTree did not preserve ancestor hub chain: %+v", pruned)
	}
	if pruned[0].Children[0].Children[0].VendorID != 0x1d50 {
		t.Fatalf("unexpected leaf: %+v", pruned[0].Children[0].Children[0])
	}
}
