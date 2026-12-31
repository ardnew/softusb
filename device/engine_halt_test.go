package device

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestEndpointHaltDelegatesNativeSetAndClear(t *testing.T) {
	h := &actionHardware{engineHardware: &engineHardware{}}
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
	completeStatus(t, e, 3003)
	for _, tc := range []struct {
		request uint8
		want    bool
	}{{3, true}, {1, false}} {
		if _, c := e.Setup(
			usb.Setup{RequestType: 2, Request: tc.request, Index: 0x81},
			3004,
		); c != usb.OK {
			t.Fatal(c)
		}
		if h.haltAddr != 0x81 || h.halt != tc.want || h.haltCalls == 0 {
			t.Fatalf(
				"native halt call: address=%02x halted=%v want=%v",
				h.haltAddr,
				h.halt,
				tc.want,
			)
		}
		completeStatus(t, e, 3005)
	}
	if h.haltCalls != 2 {
		t.Fatalf("native halt calls=%d", h.haltCalls)
	}
}

type hidDescriptorHandler struct {
	last  usb.Setup
	calls int
}

func (h *hidDescriptorHandler) Control(
	s usb.Setup,
	_ []byte,
) (Reply, usb.Code) {
	h.last = s
	h.calls++
	return Reply{Kind: DataIN, Data: []byte{0x11, 0x22}}, usb.OK
}

func (*hidDescriptorHandler) ControlOUT(
	usb.Setup,
	[]byte,
) usb.Code {
	return usb.OK
}

func (*hidDescriptorHandler) BusReset() usb.Code { return usb.OK }

func TestHIDDescriptorRequestsRouteToInterfaceHandler(t *testing.T) {
	h := &hidDescriptorHandler{}
	e := &Engine{}
	mem := Storage{
		OUT:                make([]byte, 64),
		Reply:              make([]byte, 16),
		Interfaces:         make([]InterfaceSetting, 4),
		ProposedInterfaces: make([]InterfaceSetting, 4),
		Endpoints:          make([]Endpoint, 8),
		ProposedEndpoints:  make([]Endpoint, 8),
	}
	if c := e.Init(interfaceImage(), h, &engineHardware{}, mem); c != usb.OK {
		t.Fatal(c)
	}
	for _, typ := range []uint8{0x21, 0x22} {
		s := usb.Setup{
			RequestType: 0x81,
			Request:     6,
			Value:       uint16(typ) << 8,
			Index:       0,
			Length:      2,
		}
		if _, c := e.Setup(s, uint64(typ)); c != usb.OK {
			t.Fatalf("descriptor type %02x: %v", typ, c)
		}
		p, c := e.Next(uint64(typ))
		if c != usb.OK || p.Stage != DataStageIN || len(p.Data) != 2 ||
			p.Data[0] != 0x11 ||
			h.last != s {
			t.Fatalf("descriptor route: %+v %v setup=%+v", p, c, h.last)
		}
		if c = completeNative(e, p.Token, 2, uint64(typ)+1); c != usb.OK {
			t.Fatal(c)
		}
		status, c := e.Next(uint64(typ) + 2)
		if c != usb.OK || status.Stage != StatusStageOUT {
			t.Fatal(status, c)
		}
		if c = completeNative(e, status.Token, 0, uint64(typ)+3); c != usb.OK {
			t.Fatal(c)
		}
	}
	if h.calls != 2 {
		t.Fatalf("handler calls=%d", h.calls)
	}
}
