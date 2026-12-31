package class

import (
	"testing"

	"github.com/ardnew/softusb/device"
	"github.com/ardnew/softusb/usb"
)

func TestHIDClassControlsAndReset(t *testing.T) {
	calls := 0
	consumer := &testReportConsumer{calls: &calls}
	h := HID{
		Interface: 4,
		Boot:      true,
		ReportDescriptor: []byte{
			0x05, 0x01, 0x09, 0x06, 0xa1, 0x01, 0x85, 0x02,
			0x75, 0x08, 0x95, 0x08, 0x81, 0x02, 0x95, 0x01,
			0x91, 0x02, 0xc0,
		},
		Reports: []HIDReport{
			{Type: HIDInputReport, ID: 2, Buffer: make([]byte, 8)},
			{Type: HIDOutputReport, ID: 2, Buffer: make([]byte, 1)},
		},
		Idle:      []HIDIdle{{ID: 2, Duration: 7}},
		GetReport: consumer,
		SetReport: consumer,
	}
	var scratch [32]byte
	r, code := h.Control(
		usb.Setup{
			RequestType: 0x81,
			Request:     6,
			Value:       0x2200,
			Index:       4,
			Length:      32,
		},
		scratch[:],
	)
	if code != usb.OK || r.Kind != device.DataIN ||
		len(r.Data) != len(h.ReportDescriptor) {
		t.Fatalf("report descriptor: %#v %v", r, code)
	}
	r, code = h.Control(
		usb.Setup{
			RequestType: 0xa1,
			Request:     1,
			Value:       uint16(HIDInputReport)<<8 | 2,
			Index:       4,
			Length:      9,
		},
		scratch[:],
	)
	if code != usb.OK || len(r.Data) != 9 || scratch[0] != 2 ||
		scratch[1] != 9 {
		t.Fatalf("get report: %#v %v", r, code)
	}
	_, code = h.Control(
		usb.Setup{RequestType: 0xa1, Request: 2, Index: 4, Value: 2, Length: 1},
		scratch[:],
	)
	if code != usb.OK || scratch[0] != 7 {
		t.Fatalf("get idle: %v %d", code, scratch[0])
	}
	_, code = h.Control(
		usb.Setup{RequestType: 0x21, Request: 10, Index: 4, Value: 0x0900},
		scratch[:],
	)
	if code != usb.OK {
		t.Fatalf("set idle: %v", code)
	}
	if v, _ := h.IdleDuration(2); v != 9 {
		t.Fatalf("idle=%d", v)
	}
	_, code = h.Control(
		usb.Setup{RequestType: 0x21, Request: 11, Index: 4, Value: 0},
		scratch[:],
	)
	if code != usb.OK || h.Protocol() != 0 {
		t.Fatalf("set protocol: %v %d", code, h.Protocol())
	}
	out := usb.Setup{
		RequestType: 0x21,
		Request:     9,
		Value:       uint16(HIDOutputReport)<<8 | 2,
		Index:       4,
		Length:      1,
	}
	if code = h.ControlOUT(out, []byte{5}); code != usb.OK || calls != 1 {
		t.Fatalf("set report: %v calls=%d", code, calls)
	}
	if code = h.ControlOUT(
		out,
		[]byte{6},
	); code != usb.Malformed || calls != 2 ||
		h.Reports[1].Buffer[0] != 5 {
		t.Fatalf(
			"failed report changed state: %v calls=%d data=%v",
			code,
			calls,
			h.Reports[1].Buffer,
		)
	}
	if code = h.BusReset(); code != usb.OK || h.Protocol() != 1 {
		t.Fatalf("reset: %v protocol=%d", code, h.Protocol())
	}
	if v, _ := h.IdleDuration(2); v != 0 {
		t.Fatalf("reset idle=%d", v)
	}
}

func TestCDCExactRequestsAndFailedOUT(t *testing.T) {
	old := CDCLineCoding{Rate: 9600, StopBits: 0, Parity: 0, DataBits: 8}
	consumer := &testCDCConsumer{failRate: 123}
	c := CDCACM{
		ControlInterface:    3,
		LineCoding:          old,
		SetLineCoding:       consumer,
		SetControlLineState: consumer,
		SendBreak:           consumer,
	}
	var scratch [8]byte
	r, code := c.Control(
		usb.Setup{RequestType: 0xa1, Request: 0x21, Index: 3, Length: 7},
		scratch[:],
	)
	if code != usb.OK || r.Data[0] != 0x80 || r.Data[1] != 0x25 {
		t.Fatalf("GET_LINE_CODING: %v %#v", code, r)
	}
	set := usb.Setup{RequestType: 0x21, Request: 0x20, Index: 3, Length: 7}
	if reply, cod := c.Control(
		set,
		scratch[:],
	); cod != usb.OK ||
		reply.Kind != device.DataOUT {
		t.Fatalf("SET_LINE_CODING setup: %#v %v", reply, cod)
	}
	bad := []byte{123, 0, 0, 0, 0, 0, 8}
	if code = c.ControlOUT(
		set,
		bad,
	); code != usb.IOFailure ||
		c.LineCoding != old {
		t.Fatalf("failed OUT changed coding: %v %#v", code, c.LineCoding)
	}
	good := []byte{0x00, 0xc2, 0x01, 0, 0, 2, 7}
	if code = c.ControlOUT(
		set,
		good,
	); code != usb.OK || c.LineCoding.Rate != 115200 ||
		c.LineCoding.Parity != 2 {
		t.Fatalf("coding apply: %v %#v", code, c.LineCoding)
	}
	if _, code = c.Control(
		usb.Setup{RequestType: 0xa1, Request: 0x21, Index: 0, Length: 7},
		scratch[:],
	); code == usb.OK {
		t.Fatal("accepted wrong interface")
	}
	if _, code = c.Control(
		usb.Setup{
			RequestType: 0xa1,
			Request:     0x22,
			Index:       3,
			Value:       0,
			Length:      1,
		},
		scratch[:],
	); code == usb.OK {
		t.Fatal("accepted data for no-data request")
	}
}

func TestBOTAndNonzeroRouter(t *testing.T) {
	resets := 0
	transport := &testBOTTransport{calls: &resets}
	b := BOT{Interface: 7, MaxLUN: 2, ResetTransport: transport}
	r := Router{Bindings: []Binding{{Interface: 7, Handler: &b}}}
	var scratch [2]byte
	reply, code := r.Control(
		usb.Setup{RequestType: 0xa1, Request: 0xfe, Index: 7, Length: 1},
		scratch[:],
	)
	if code != usb.OK || reply.Data[0] != 2 {
		t.Fatalf("max lun: %#v %v", reply, code)
	}
	if _, code = r.Control(
		usb.Setup{RequestType: 0xa1, Request: 0xfe, Index: 0, Length: 1},
		scratch[:],
	); code == usb.OK {
		t.Fatal("routed interface zero")
	}
	if _, code = r.Control(
		usb.Setup{RequestType: 0x41, Request: 0xff, Index: 7},
		scratch[:],
	); code == usb.OK {
		t.Fatal("accepted non-class reset")
	}
	if _, code = r.Control(
		usb.Setup{RequestType: 0x21, Request: 0xff, Index: 7},
		scratch[:],
	); code != usb.OK ||
		resets != 1 {
		t.Fatalf("reset: %v count=%d", code, resets)
	}
	if code = r.BusReset(); code != usb.OK || resets != 2 {
		t.Fatalf("bus reset: %v count=%d", code, resets)
	}
}

func TestCDCDescriptorReferences(t *testing.T) {
	var dst [19]byte
	d := CDCDescriptors{
		BCDCDC:           0x0110,
		ControlInterface: 4,
		DataInterface:    9,
		ACM:              &CDCACM{ControlInterface: 4},
	}
	if code := d.MarshalTo(dst[:]); code != usb.OK {
		t.Fatal(code)
	}
	if dst[3] != 0x10 || dst[4] != 1 || dst[8] != 0 || dst[9] != 9 ||
		dst[13] != 0 ||
		dst[17] != 4 ||
		dst[18] != 9 {
		t.Fatalf("bad CDC functional descriptor fields: %v", dst)
	}
}
