package device

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func interfaceImage() usb.Image {
	d := make([]byte, 18)
	copy(d, []byte{18, 1, 0, 2, 0, 0, 0, 8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1})
	cfg := []byte{
		9,
		2,
		34,
		0,
		1,
		1,
		0,
		0xa0,
		50,
		9,
		4,
		0,
		0,
		0,
		3,
		0,
		0,
		0,
		9,
		4,
		0,
		1,
		1,
		3,
		0,
		0,
		0,
		7,
		5,
		0x81,
		1,
		64,
		0,
		1,
	}
	return usb.Image{
		Speed:          usb.Full,
		Device:         d,
		Configurations: [][]byte{cfg},
		Languages:      []byte{4, 3, 9, 4},
	}
}

func TestChapterNineAlternateSettingAndSynchFrame(t *testing.T) {
	h := &actionHardware{engineHardware: &engineHardware{}, frame: 0x345}
	e := &Engine{}
	mem := Storage{
		OUT:                make([]byte, 64),
		Reply:              make([]byte, 64),
		Interfaces:         make([]InterfaceSetting, 4),
		ProposedInterfaces: make([]InterfaceSetting, 4),
		Endpoints:          make([]Endpoint, 8),
		ProposedEndpoints:  make([]Endpoint, 8),
	}
	if c := e.Init(interfaceImage(), engineHandler{}, h, mem); c != usb.OK {
		t.Fatal(c)
	}
	addressDevice(t, e, 0)
	if _, c := e.Setup(
		usb.Setup{RequestType: 0, Request: 9, Value: 1},
		3000,
	); c != usb.OK {
		t.Fatal(c)
	}
	completeStatus(t, e, 3001)
	if _, c := e.Setup(
		usb.Setup{RequestType: 1, Request: 11, Value: 1, Index: 0},
		3002,
	); c != usb.OK {
		t.Fatal(c)
	}
	if h.activation.Scope != SelectInterface || h.activation.Interface != 0 {
		t.Fatalf("alternate activation %+v", h.activation)
	}
	completeStatus(t, e, 3003)
	if _, c := e.Setup(
		usb.Setup{RequestType: 0x82, Request: 12, Index: 0x81, Length: 2},
		3004,
	); c != usb.OK {
		t.Fatal(c)
	}
	p, c := e.Next(3004)
	if c != usb.OK || len(p.Data) != 2 || p.Data[0] != 0x45 ||
		p.Data[1] != 0x03 {
		t.Fatalf("frame response %v code %v", p.Data, c)
	}
	if c = completeNative(e, p.Token, 2, 3005); c != usb.OK {
		t.Fatal(c)
	}
	if e.Snapshot().Stage != StatusStageOUT {
		t.Fatal(e.Snapshot())
	}
}

func TestInitNormalizesInterfaceAndEndpointStoragePairs(t *testing.T) {
	e := &Engine{}
	mem := Storage{
		OUT:                make([]byte, 64),
		Reply:              make([]byte, 64),
		Interfaces:         make([]InterfaceSetting, 4),
		ProposedInterfaces: make([]InterfaceSetting, 2),
		Endpoints:          make([]Endpoint, 2),
		ProposedEndpoints:  make([]Endpoint, 4),
	}
	if c := e.Init(
		interfaceImage(),
		engineHandler{},
		&engineHardware{},
		mem,
	); c != usb.OK {
		t.Fatal(c)
	}
	if len(e.mem.Interfaces) != 2 ||
		len(e.mem.ProposedInterfaces) != 2 ||
		len(e.mem.Endpoints) != 2 ||
		len(e.mem.ProposedEndpoints) != 2 {
		t.Fatalf("storage lengths: %+v", e.mem)
	}
	if c := e.installConfiguration(1); c != usb.OK {
		t.Fatalf("install configuration: %v", c)
	}
}
