package device

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

type captureHandler struct{ got []byte }

func (*captureHandler) Control(usb.Setup, []byte) (Reply, usb.Code) {
	return Reply{Kind: DataOUT}, usb.OK
}

func (h *captureHandler) ControlOUT(_ usb.Setup, b []byte) usb.Code {
	h.got = append(h.got, b...)
	return usb.OK
}
func (*captureHandler) BusReset() usb.Code { return usb.OK }

func TestReplacementSetupQuiescesAndInvalidatesOldStage(t *testing.T) {
	e, _ := newTestEngine(t)
	if _, c := e.Setup(
		usb.Setup{
			RequestType: 0x80,
			Request:     6,
			Value:       uint16(usb.DescriptorDevice) << 8,
			Length:      18,
		},
		0,
	); c != usb.OK {
		t.Fatal(c)
	}
	p, c := e.Next(0)
	if c != usb.OK {
		t.Fatal(c)
	}
	epoch, c := e.Setup(usb.Setup{RequestType: 0x80, Request: 5, Value: 4}, 1)
	if c != usb.OK || epoch == p.Token.Epoch {
		t.Fatalf("replacement: epoch=%d code=%v", epoch, c)
	}
	if c = completeNative(e, p.Token, 8, 2); c != usb.Stale {
		t.Fatalf("old stage completion=%v", c)
	}
}

func TestControlOUTConsumesExactFullDataBeforeStatus(t *testing.T) {
	h := &captureHandler{}
	e := &Engine{}
	mem := Storage{
		OUT:                make([]byte, 32),
		Reply:              make([]byte, 16),
		Interfaces:         make([]InterfaceSetting, 4),
		ProposedInterfaces: make([]InterfaceSetting, 4),
		Endpoints:          make([]Endpoint, 4),
		ProposedEndpoints:  make([]Endpoint, 4),
	}
	if c := e.Init(engineImage(), h, &engineHardware{}, mem); c != usb.OK {
		t.Fatal(c)
	}
	if _, c := e.Setup(
		usb.Setup{RequestType: 0x40, Request: 0x55, Length: 16},
		0,
	); c != usb.OK {
		t.Fatal(c)
	}
	for i := range 2 {
		p, c := e.Next(uint64(i))
		if c != usb.OK || p.Stage != DataStageOUT || len(p.Data) != 8 ||
			p.Data1 != (i == 0) {
			t.Fatalf("OUT packet %d: %+v %v", i, p, c)
		}
		for j := range p.Data {
			p.Data[j] = byte(i*8 + j)
		}
		if c = completeNative(e, p.Token, 8, uint64(i+1)); c != usb.OK {
			t.Fatal(c)
		}
		if i == 0 && (len(h.got) != 0 || e.Snapshot().Stage != DataStageOUT) {
			t.Fatal("consumer/status before complete OUT data")
		}
	}
	p, c := e.Next(3)
	if c != usb.OK || p.Stage != StatusStageIN || !p.Data1 {
		t.Fatalf("OUT status PID: %+v %v", p, c)
	}
	if c = completeNative(e, p.Token, 0, 4); c != usb.OK {
		t.Fatal(c)
	}
	if len(h.got) != 16 || e.Snapshot().Stage != Idle {
		t.Fatalf(
			"consumer received %d bytes, stage %v",
			len(h.got),
			e.Snapshot().Stage,
		)
	}
	for i, b := range h.got {
		if b != byte(i) {
			t.Fatalf("payload[%d]=%d", i, b)
		}
	}
}

func TestFaultedEngineStaysFaultedAfterOutstandingCompletion(t *testing.T) {
	e, h := newTestEngine(t)
	if _, c := e.Setup(usb.Setup{Request: 5, Value: 7}, 0); c != usb.OK {
		t.Fatal(c)
	}
	packet, c := e.Next(0)
	if c != usb.OK {
		t.Fatal(c)
	}
	h.abortCode = usb.IOFailure
	if c = e.Reset(engineImage(), 1); c != usb.IOFailure ||
		e.Snapshot().Stage != Faulted || !e.outstanding {
		t.Fatalf("failed reset: code=%v snapshot=%+v outstanding=%v",
			c, e.Snapshot(), e.outstanding)
	}
	h.abortCode = usb.OK
	if c = e.Complete(packet.Token, usb.IOFailure, 0, 2); c != usb.IOFailure ||
		e.Snapshot().Stage != Faulted || e.outstanding {
		t.Fatalf("failed completion: code=%v snapshot=%+v outstanding=%v",
			c, e.Snapshot(), e.outstanding)
	}
}

func TestFaultedEngineDeadlineDoesNotClearFaultOrOutstanding(t *testing.T) {
	e, h := newTestEngine(t)
	if _, c := e.Setup(usb.Setup{Request: 5, Value: 7}, 0); c != usb.OK {
		t.Fatal(c)
	}
	packet, c := e.Next(0)
	if c != usb.OK {
		t.Fatal(c)
	}
	h.abortCode = usb.IOFailure
	if c = e.Reset(engineImage(), 1); c != usb.IOFailure {
		t.Fatal(c)
	}
	h.abortCode = usb.OK
	if c = e.Poll(50001); c != usb.OK ||
		e.Snapshot().Stage != Faulted || !e.outstanding {
		t.Fatalf(
			"expired faulted deadline: code=%v snapshot=%+v outstanding=%v",
			c,
			e.Snapshot(),
			e.outstanding,
		)
	}
	if c = e.Complete(
		packet.Token,
		usb.IOFailure,
		0,
		50002,
	); c != usb.IOFailure ||
		e.Snapshot().Stage != Faulted {
		t.Fatalf("completion after deadline: code=%v snapshot=%+v",
			c, e.Snapshot())
	}
}

func TestResetAfterDisconnectRequiresStorageRebind(t *testing.T) {
	e, h := newTestEngine(t)
	if c := e.Disconnect(0); c != usb.OK {
		t.Fatal(c)
	}
	if c := e.Reset(engineImage(), 1); c != usb.InvalidState ||
		!e.disconnected {
		t.Fatalf("reset disconnected engine: code=%v disconnected=%v",
			c, e.disconnected)
	}
	mem := Storage{
		OUT:                make([]byte, 64),
		Reply:              make([]byte, 64),
		Interfaces:         make([]InterfaceSetting, 4),
		ProposedInterfaces: make([]InterfaceSetting, 4),
		Endpoints:          make([]Endpoint, 8),
		ProposedEndpoints:  make([]Endpoint, 8),
	}
	if c := e.Init(engineImage(), engineHandler{}, h, mem); c != usb.OK {
		t.Fatalf("rebind storage: %v", c)
	}
	if c := e.Reset(engineImage(), 2); c != usb.OK {
		t.Fatalf("reset after rebind: %v", c)
	}
}
