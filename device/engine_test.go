package device

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

type engineHandler struct{}

func (engineHandler) Control(
	usb.Setup,
	[]byte,
) (Reply, usb.Code) {
	return Reply{}, usb.Unsupported
}

func (engineHandler) ControlOUT(
	usb.Setup,
	[]byte,
) usb.Code {
	return usb.OK
}

func (engineHandler) BusReset() usb.Code { return usb.OK }

type engineHardware struct {
	address    uint8
	failCommit bool
	abortCode  usb.Code
}

func (h *engineHardware) AbortControl() usb.Code    { return h.abortCode }
func (*engineHardware) Prepare(Activation) usb.Code { return usb.OK }
func (h *engineHardware) Commit() usb.Code {
	if h.failCommit {
		return usb.IOFailure
	}
	return usb.OK
}

func (*engineHardware) Rollback() usb.Code { return usb.OK }

func (h *engineHardware) SetAddress(
	a uint8,
) usb.Code {
	h.address = a
	return usb.OK
}

func (*engineHardware) SetHalt(
	usb.EndpointAddress,
	bool,
) usb.Code {
	return usb.OK
}

func (*engineHardware) Halted(
	usb.EndpointAddress,
) (bool, usb.Code) {
	return false, usb.OK
}

func (*engineHardware) Frame(
	usb.EndpointAddress,
) (uint16, usb.Code) {
	return 0, usb.OK
}

func (*engineHardware) TestModeSupported(
	uint8,
) bool {
	return false
}

func (*engineHardware) TestMode(
	uint8,
) usb.Code {
	return usb.Unsupported
}

func engineImage() usb.Image {
	d := make([]byte, 18)
	copy(d, []byte{18, 1, 0, 2, 0, 0, 0, 8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1})
	c := []byte{9, 2, 9, 0, 0, 1, 0, 0x80, 50}
	return usb.Image{
		Speed:          usb.Full,
		Device:         d,
		Configurations: [][]byte{c},
		Languages:      []byte{4, 3, 9, 4},
	}
}

func newTestEngine(t *testing.T) (*Engine, *engineHardware) {
	t.Helper()
	h := &engineHardware{}
	e := &Engine{}
	m := Storage{
		OUT:                make([]byte, 64),
		Reply:              make([]byte, 64),
		Interfaces:         make([]InterfaceSetting, 4),
		ProposedInterfaces: make([]InterfaceSetting, 4),
		Endpoints:          make([]Endpoint, 8),
		ProposedEndpoints:  make([]Endpoint, 8),
	}
	if c := e.Init(engineImage(), engineHandler{}, h, m); c != usb.OK {
		t.Fatal(c)
	}
	return e, h
}

func TestSetAddressCommitsAfterStatusAndRecovers(t *testing.T) {
	e, h := newTestEngine(t)
	_, c := e.Setup(usb.Setup{RequestType: 0x80, Request: 5, Value: 7}, 0)
	if c != usb.OK {
		t.Fatal(c)
	}
	p, c := e.Next(0)
	if c != usb.OK || p.Stage != StatusStageIN {
		t.Fatalf("status packet=%+v code=%v", p, c)
	}
	if h.address != 0 {
		t.Fatal("address changed before status")
	}
	if c = completeNative(e, p.Token, 0, 10); c != usb.OK {
		t.Fatal(c)
	}
	if h.address != 7 || e.Snapshot().Stage != Recovering {
		t.Fatal("address/recovery not applied")
	}
	if c = e.Poll(2009); c != usb.OK || e.Snapshot().Stage != Recovering {
		t.Fatal("recovery ended early")
	}
	if c = e.Poll(2010); c != usb.OK || e.Snapshot().Stage != Idle {
		t.Fatal("recovery did not end at boundary")
	}
}

func TestStageBorrowAndStaleToken(t *testing.T) {
	e, _ := newTestEngine(t)
	_, c := e.Setup(
		usb.Setup{
			RequestType: 0x80,
			Request:     6,
			Value:       uint16(usb.DescriptorDevice) << 8,
			Length:      18,
		},
		0,
	)
	if c != usb.OK {
		t.Fatal(c)
	}
	p, c := e.Next(0)
	if c != usb.OK {
		t.Fatal(c)
	}
	if _, c = e.Next(0); c != usb.Busy {
		t.Fatalf("second borrow=%v", c)
	}
	if c = completeNative(
		e,
		StageToken{Epoch: p.Token.Epoch, Sequence: p.Token.Sequence + 1},
		8,
		1,
	); c != usb.Stale {
		t.Fatalf("stale completion=%v", c)
	}
	if c = completeNative(e, p.Token, len(p.Data), 1); c != usb.OK {
		t.Fatal(c)
	}
	if e.Snapshot().Stage != DataStageIN {
		t.Fatal(e.Snapshot())
	}
}

func TestRejectedRequestStalls(t *testing.T) {
	e, _ := newTestEngine(t)
	_, c := e.Setup(usb.Setup{RequestType: 0x80, Request: 5, Value: 128}, 0)
	if c == usb.OK || e.Snapshot().Stage != Stalled {
		t.Fatalf("invalid address accepted: %v %v", c, e.Snapshot().Stage)
	}
}
