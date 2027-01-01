package device

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func completeNative(
	e *Engine,
	token StageToken,
	actual int,
	now uint64,
) usb.Code {
	if e.outstanding && e.token == token && !e.ready {
		if code := e.Ready(token, now); code != usb.OK {
			return code
		}
	}
	return e.Complete(token, usb.OK, actual, now)
}

func TestReadyStopsDeviceDeadlineWhileHostOwnsStatus(t *testing.T) {
	e, h := newTestEngine(t)
	if _, code := e.Setup(usb.Setup{Request: 5, Value: 7}, 0); code != usb.OK {
		t.Fatal(code)
	}
	packet, code := e.Next(0)
	if code != usb.OK {
		t.Fatal(code)
	}
	if code = e.Complete(packet.Token, usb.OK, 0, 1); code != usb.InvalidState {
		t.Fatalf("completion without readiness: %v", code)
	}
	if _, code = e.Next(1); code != usb.Busy {
		t.Fatalf("invalid completion lost stage borrow: %v", code)
	}
	if code = e.Ready(packet.Token, 49999); code != usb.OK {
		t.Fatal(code)
	}
	if code = e.Poll(6000000); code != usb.OK || h.address != 0 {
		t.Fatalf(
			"host delay consumed processing budget: %v address=%d",
			code,
			h.address,
		)
	}
	if code = e.Complete(
		packet.Token,
		usb.OK,
		0,
		6000000,
	); code != usb.OK ||
		h.address != 7 {
		t.Fatalf(
			"successful Status did not commit address: %v address=%d",
			code,
			h.address,
		)
	}
	if e.Snapshot().RecoveryUntil != 6002000 {
		t.Fatal(e.Snapshot())
	}
}

func TestReadinessDeadlineRetiresStageBeforeLateCompletion(t *testing.T) {
	e, h := newTestEngine(t)
	if _, code := e.Setup(usb.Setup{Request: 5, Value: 7}, 0); code != usb.OK {
		t.Fatal(code)
	}
	packet, code := e.Next(0)
	if code != usb.OK {
		t.Fatal(code)
	}
	if code = e.Ready(packet.Token, 50001); code != usb.TimedOut {
		t.Fatalf("late readiness: %v", code)
	}
	if code = e.Complete(
		packet.Token,
		usb.OK,
		0,
		50002,
	); code != usb.Stale ||
		h.address != 0 {
		t.Fatalf(
			"late completion committed address: %v address=%d",
			code,
			h.address,
		)
	}
}

func TestOUTProcessingBudgetExcludesHostWaitAndIncludesFinalStatus(
	t *testing.T,
) {
	e, _ := newTestEngine(t)
	e.handler = &captureHandler{}
	if _, code := e.Setup(
		usb.Setup{RequestType: 0x40, Request: 1, Length: 16},
		0,
	); code != usb.OK {
		t.Fatal(code)
	}
	packet, code := e.Next(0)
	if code != usb.OK {
		t.Fatal(code)
	}
	if code = e.Ready(packet.Token, 1000000); code != usb.OK {
		t.Fatal(code)
	}
	if code = e.Complete(packet.Token, usb.OK, 8, 10000000); code != usb.OK {
		t.Fatal(code)
	}
	packet, code = e.Next(10000000)
	if code != usb.OK {
		t.Fatal(code)
	}
	if code = e.Ready(packet.Token, 11000000); code != usb.OK {
		t.Fatal(code)
	}
	if code = e.Complete(packet.Token, usb.OK, 8, 20000000); code != usb.OK {
		t.Fatal(code)
	}
	packet, code = e.Next(20000000)
	if code != usb.OK || packet.Stage != StatusStageIN {
		t.Fatal(packet, code)
	}
	// Two seconds have been spent preparing OUT packets. Status has the
	// remaining three seconds, not the unrelated 50 ms budget for IN/no-data
	// requests.
	if code = e.Ready(packet.Token, 22999999); code != usb.OK {
		t.Fatalf("remaining OUT processing budget: %v", code)
	}
	if code = e.Complete(packet.Token, usb.OK, 0, 30000000); code != usb.OK {
		t.Fatal(code)
	}
}

func TestOUTRequestMustBeAdmittedBeforeReceivingData(t *testing.T) {
	e, _ := newTestEngine(t)
	if _, code := e.Setup(
		usb.Setup{RequestType: 0x40, Request: 1, Length: 8},
		0,
	); code != usb.Unsupported {
		t.Fatalf("preflight rejection: %v", code)
	}
	if _, code := e.Next(
		0,
	); code != usb.InvalidState ||
		e.Snapshot().Stage != Stalled {
		t.Fatalf(
			"rejected OUT still accepts data: %v %v",
			code,
			e.Snapshot().Stage,
		)
	}
}

type borrowedHandler struct{ data []byte }

func (h *borrowedHandler) Control(usb.Setup, []byte) (Reply, usb.Code) {
	return Reply{Kind: DataIN, Data: h.data}, usb.OK
}

func (*borrowedHandler) ControlOUT(
	usb.Setup,
	[]byte,
) usb.Code {
	return usb.Unsupported
}
func (*borrowedHandler) BusReset() usb.Code { return usb.OK }

func TestBorrowedINResponseIsNotLimitedByReplyScratch(t *testing.T) {
	e, _ := newTestEngine(t)
	payload := [80]byte{}
	for i := range payload {
		payload[i] = byte(i)
	}
	e.handler = &borrowedHandler{data: payload[:]}
	if _, code := e.Setup(
		usb.Setup{RequestType: 0xc0, Request: 1, Length: 80},
		0,
	); code != usb.OK {
		t.Fatal(code)
	}
	received := 0
	for e.Snapshot().Stage == DataStageIN {
		packet, code := e.Next(uint64(received))
		if code != usb.OK {
			t.Fatal(code)
		}
		for _, b := range packet.Data {
			if b != byte(received) {
				t.Fatalf("byte %d: %d", received, b)
			}
			received++
		}
		if code = completeNative(
			e,
			packet.Token,
			len(packet.Data),
			uint64(received),
		); code != usb.OK {
			t.Fatal(code)
		}
	}
	if received != len(payload) || e.Snapshot().Stage != StatusStageOUT {
		t.Fatalf(
			"response truncated: received=%d stage=%v",
			received,
			e.Snapshot().Stage,
		)
	}
}

func TestZeroLengthDescriptorRequestHasOnlyINStatus(t *testing.T) {
	e, _ := newTestEngine(t)
	if _, code := e.Setup(
		usb.Setup{
			RequestType: 0x80,
			Request:     6,
			Value:       uint16(usb.DescriptorDevice) << 8,
		},
		0,
	); code != usb.OK {
		t.Fatal(code)
	}
	packet, code := e.Next(0)
	if code != usb.OK || packet.Stage != StatusStageIN ||
		len(packet.Data) != 0 ||
		!packet.Data1 {
		t.Fatal(packet, code)
	}
	if code = completeNative(
		e,
		packet.Token,
		0,
		1,
	); code != usb.OK ||
		e.Snapshot().Stage != Idle {
		t.Fatal(code, e.Snapshot())
	}
}

type testModeHardware struct {
	engineHardware
	selector uint8
}

func (*testModeHardware) TestModeSupported(selector uint8) bool {
	return selector >= 1 && selector <= 5
}

func (h *testModeHardware) TestMode(
	selector uint8,
) usb.Code {
	h.selector = selector
	return usb.OK
}

func TestHighSpeedTestModeIsAdmittedInEveryDeviceState(t *testing.T) {
	for _, state := range []struct{ address, configuration uint8 }{{0, 0}, {4, 0}, {4, 1}} {
		e, _ := newTestEngine(t)
		e.image.Speed = usb.High
		e.snap.Address = state.address
		e.snap.Configuration = state.configuration
		hardware := &testModeHardware{}
		e.hw = hardware
		if _, code := e.Setup(
			usb.Setup{Request: 3, Value: 2, Index: 1 << 8},
			0,
		); code != usb.OK {
			t.Fatalf("state %+v: %v", state, code)
		}
		if hardware.selector != 0 {
			t.Fatal("entered TEST_MODE before Status")
		}
		packet, code := e.Next(0)
		if code != usb.OK {
			t.Fatal(code)
		}
		if code = completeNative(
			e,
			packet.Token,
			0,
			1,
		); code != usb.OK ||
			hardware.selector != 1 {
			t.Fatalf(
				"state %+v: %v selector=%d",
				state,
				code,
				hardware.selector,
			)
		}
	}
}
