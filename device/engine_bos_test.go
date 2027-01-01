package device

import (
	"bytes"
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestGetDescriptorBOS(t *testing.T) {
	var capBuf [24]byte
	if c := (usb.WebUSBPlatformCapability{
		VendorCode:  0x21,
		LandingPage: 1,
	}).MarshalTo(capBuf[:]); c != usb.OK {
		t.Fatalf("MarshalTo: %v", c)
	}
	var bosBuf [29]byte
	n, c := usb.MarshalBOS(bosBuf[:], capBuf[:])
	if c != usb.OK {
		t.Fatalf("MarshalBOS: %v", c)
	}

	img := engineImage()
	img.Device[2], img.Device[3] = 0x01, 0x02 // bcdUSB 2.01
	img.Device[7] = 64                        // bMaxPacketSize0 = 64
	img.BOS = bosBuf[:n]

	e := &Engine{}
	m := Storage{
		OUT:                make([]byte, 64),
		Reply:              make([]byte, 64),
		Interfaces:         make([]InterfaceSetting, 4),
		ProposedInterfaces: make([]InterfaceSetting, 4),
		Endpoints:          make([]Endpoint, 8),
		ProposedEndpoints:  make([]Endpoint, 8),
	}
	if c := e.Init(img, engineHandler{}, &engineHardware{}, m); c != usb.OK {
		t.Fatalf("Init: %v", c)
	}

	// Read full BOS descriptor via standard GET_DESCRIPTOR.
	setup := usb.Setup{
		RequestType: 0x80,
		Request:     6,
		Value:       uint16(usb.DescriptorBOS) << 8,
		Length:      uint16(n),
	}
	if _, c := e.Setup(setup, 1); c != usb.OK {
		t.Fatalf("Setup(BOS): %v", c)
	}
	p, c := e.Next(2)
	if c != usb.OK || p.Stage != DataStageIN {
		t.Fatalf("Next = (%+v, %v), want DataStageIN", p, c)
	}
	if !bytes.Equal(p.Data, bosBuf[:n]) {
		t.Fatalf("BOS data = %x, want %x", p.Data, bosBuf[:n])
	}
	if c := completeNative(e, p.Token, len(p.Data), 3); c != usb.OK {
		t.Fatalf("Complete(IN): %v", c)
	}

	// Non-zero descriptor index stalls.
	bad := setup
	bad.Value = uint16(usb.DescriptorBOS)<<8 | 1
	if _, c := e.Setup(bad, 4); c != usb.Stall {
		t.Fatalf("Setup(BOS index=1) = %v, want Stall", c)
	}

	// Engine without BOS stalls GET_DESCRIPTOR(BOS).
	eNoBOS, _ := newTestEngine(t)
	if _, c := eNoBOS.Setup(setup, 1); c != usb.Stall {
		t.Fatalf("Setup(BOS without Image.BOS) = %v, want Stall", c)
	}
}
