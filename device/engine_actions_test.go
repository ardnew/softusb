package device

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

type actionHardware struct {
	*engineHardware
	activation                   Activation
	failCommit, failRollback     bool
	prepares, commits, rollbacks int
	frame                        uint16
	haltAddr                     usb.EndpointAddress
	halt                         bool
	haltCalls                    int
}

func (h *actionHardware) Prepare(a Activation) usb.Code {
	h.activation = a
	h.prepares++
	return usb.OK
}

func (h *actionHardware) Commit() usb.Code {
	h.commits++
	if h.failCommit {
		return usb.IOFailure
	}
	return usb.OK
}

func (h *actionHardware) Rollback() usb.Code {
	h.rollbacks++
	if h.failRollback {
		return usb.AdapterFault
	}
	return usb.OK
}

func (h *actionHardware) Frame(
	usb.EndpointAddress,
) (uint16, usb.Code) {
	return h.frame, usb.OK
}

func (h *actionHardware) SetHalt(a usb.EndpointAddress, v bool) usb.Code {
	h.haltAddr = a
	h.halt = v
	h.haltCalls++
	return usb.OK
}

func (h *actionHardware) Halted(a usb.EndpointAddress) (bool, usb.Code) {
	return h.halt && h.haltAddr == a, usb.OK
}

func newActionEngine(t *testing.T) (*Engine, *actionHardware) {
	t.Helper()
	base := &engineHardware{}
	h := &actionHardware{engineHardware: base}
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

func completeStatus(t *testing.T, e *Engine, now uint64) {
	t.Helper()
	p, c := e.Next(now)
	if c != usb.OK {
		t.Fatal(c)
	}
	if p.Stage != StatusStageIN {
		t.Fatalf("stage %v", p.Stage)
	}
	if c = completeNative(e, p.Token, 0, now); c != usb.OK {
		t.Fatal(c)
	}
}

func addressDevice(t *testing.T, e *Engine, now uint64) {
	t.Helper()
	if _, c := e.Setup(
		usb.Setup{RequestType: 0, Request: 5, Value: 1},
		now,
	); c != usb.OK {
		t.Fatal(c)
	}
	completeStatus(t, e, now+1)
	if c := e.Poll(now + 2001); c != usb.OK {
		t.Fatal(c)
	}
}

func TestConfigurationInstallFailureAndSameValueReinitialization(t *testing.T) {
	e, h := newActionEngine(t)
	addressDevice(t, e, 0)
	h.failCommit = true
	if _, c := e.Setup(
		usb.Setup{RequestType: 0, Request: 9, Value: 1},
		3000,
	); c != usb.IOFailure {
		t.Fatalf("commit error=%v", c)
	}
	if e.Snapshot().Configuration != 0 || h.rollbacks != 1 ||
		e.Snapshot().Stage != Stalled {
		t.Fatalf(
			"failed install leaked: %+v rollback=%d",
			e.Snapshot(),
			h.rollbacks,
		)
	}
	h.failCommit = false
	if _, c := e.Setup(
		usb.Setup{RequestType: 0, Request: 9, Value: 1},
		3001,
	); c != usb.OK {
		t.Fatal(c)
	}
	if h.activation.Scope != SelectConfiguration {
		t.Fatalf("scope=%v", h.activation.Scope)
	}
	completeStatus(t, e, 3002)
	if e.Snapshot().Configuration != 1 {
		t.Fatal(e.Snapshot())
	}
	if _, c := e.Setup(
		usb.Setup{RequestType: 0, Request: 9, Value: 1},
		3003,
	); c != usb.OK {
		t.Fatal(c)
	}
	if h.prepares != 3 {
		t.Fatalf("same-value configuration was not prepared: %d", h.prepares)
	}
}

func TestFailedInstallRollbackFailureFaultsEngine(t *testing.T) {
	e, h := newActionEngine(t)
	addressDevice(t, e, 0)
	h.failCommit = true
	h.failRollback = true
	if _, c := e.Setup(
		usb.Setup{RequestType: 0, Request: 9, Value: 1},
		3000,
	); c != usb.AdapterFault ||
		e.Snapshot().Stage != Faulted {
		t.Fatalf("rollback failure: %v %+v", c, e.Snapshot())
	}
}

func TestResetInvalidatesStageAndEnforcesRecoveryBoundary(t *testing.T) {
	e, _ := newActionEngine(t)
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
	if c = e.Reset(engineImage(), 100); c != usb.OK {
		t.Fatal(c)
	}
	if c = completeNative(e, p.Token, len(p.Data), 101); c != usb.Stale {
		t.Fatalf("completion after reset=%v", c)
	}
	if e.Snapshot().RecoveryUntil != 10100 {
		t.Fatal(e.Snapshot())
	}
	if _, c = e.Setup(
		usb.Setup{
			RequestType: 0x80,
			Request:     6,
			Value:       uint16(usb.DescriptorDevice) << 8,
			Length:      18,
		},
		10099,
	); c != usb.Busy {
		t.Fatalf("early request=%v", c)
	}
	if c = e.Poll(10100); c != usb.OK {
		t.Fatal(c)
	}
	if _, c = e.Setup(
		usb.Setup{
			RequestType: 0x80,
			Request:     6,
			Value:       uint16(usb.DescriptorDevice) << 8,
			Length:      18,
		},
		10100,
	); c != usb.OK {
		t.Fatal(c)
	}
}

func TestStatusTimeoutBoundaryAndSuspendOrthogonality(t *testing.T) {
	e, _ := newActionEngine(t)
	if _, c := e.Setup(
		usb.Setup{RequestType: 0, Request: 5, Value: 1},
		0,
	); c != usb.OK {
		t.Fatal(c)
	}
	before := e.Snapshot().Stage
	if c := e.SetSuspended(
		true,
		100,
	); c != usb.OK ||
		e.Snapshot().Stage != before {
		t.Fatal("suspend changed protocol stage")
	}
	if _, c := e.Setup(
		usb.Setup{RequestType: 0, Request: 5, Value: 2},
		150,
	); c != usb.Busy {
		t.Fatalf("setup while suspended=%v", c)
	}
	if _, c := e.Next(150); c != usb.Busy {
		t.Fatalf("Next while suspended=%v", c)
	}
	if c := e.SetSuspended(
		false,
		200,
	); c != usb.OK || e.Snapshot().Stage != before ||
		e.Snapshot().RecoveryUntil != 10200 {
		t.Fatal("resume was not orthogonal/recovered")
	}
	if c := e.Poll(60100); c != usb.OK {
		t.Fatalf("timeout at extended boundary=%v", c)
	}
	if c := e.Poll(60101); c != usb.TimedOut {
		t.Fatalf("timeout=%v", c)
	}
	if e.Snapshot().Stage != Stalled {
		t.Fatalf("status did not timeout: %v", e.Snapshot().Stage)
	}
}
