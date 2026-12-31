package bot

import (
	"encoding/binary"
	"testing"

	"github.com/ardnew/softusb/usb"
)

type commandModel struct {
	plan          Plan
	read, written int
	finish, abort int
	active        bool
}

func (m *commandModel) Prepare(uint8, []byte) (Plan, usb.Code) {
	if m.active {
		return Plan{}, usb.Busy
	}
	m.active = true
	return m.plan, usb.OK
}

func (m *commandModel) Read(dst []byte) (int, usb.Code) {
	for i := range dst {
		dst[i] = byte(m.read + i + 1)
	}
	m.read += len(dst)
	return len(dst), usb.OK
}

func (m *commandModel) Write(src []byte) (int, usb.Code) {
	m.written += len(src)
	return len(src), usb.OK
}

func (m *commandModel) Finish() (Status, usb.Code) {
	m.active = false
	m.finish++
	return Passed, usb.OK
}

func (m *commandModel) Abort() usb.Code { m.active = false; m.abort++; return usb.OK }

type pipeModel struct {
	in, out      bool
	abortFailure bool
	resetFailure bool
	clears       [2]int
}

func (p *pipeModel) SetHalt(direction Direction, halt bool) usb.Code {
	if direction == DataIn {
		p.in = halt
		if !halt {
			p.clears[0]++
		}
	} else {
		p.out = halt
		if !halt {
			p.clears[1]++
		}
	}
	return usb.OK
}

func (p *pipeModel) Abort() usb.Code {
	if p.abortFailure {
		return usb.Busy
	}
	return usb.OK
}

// The model moves USB transfers, not SCSI commands. Host and device
// independently
// parse CBW/CSW and handle short packets/STALL across a 64-byte bulk boundary.
type modelLink struct {
	device        Device
	commands      commandModel
	pipes         pipeModel
	tamperTag     bool
	tamperResidue bool
	phaseResidue  bool
}

func newModelLink(t *testing.T, plan Plan) *modelLink {
	t.Helper()
	m := &modelLink{commands: commandModel{plan: plan}}
	mustCode(
		t,
		m.device.Init(
			&m.commands,
			&m.pipes,
			Limits{INMaxPacket: 64, OUTMaxPacket: 64},
		),
		usb.OK,
	)
	return m
}

func (m *modelLink) Reset() usb.Code {
	if m.pipes.resetFailure {
		return usb.IOFailure
	}
	return m.device.ResetTransport()
}

func (m *modelLink) ClearHalt(
	direction Direction,
) usb.Code {
	return m.device.ClearHalt(direction)
}

func (m *modelLink) Transfer(
	direction Direction,
	buffer []byte,
) (usb.Result, usb.Code) {
	if (direction == DataIn && m.pipes.in) ||
		(direction == DataOut && m.pipes.out) {
		return usb.Result{Status: usb.Stall}, usb.OK
	}
	if direction == DataOut && m.device.Snapshot().State == Ready {
		code := m.device.ReceiveCBW(buffer)
		if code != usb.OK {
			return usb.Result{Bytes: len(buffer)}, code
		}
		return usb.Result{Bytes: len(buffer)}, usb.OK
	}
	total := 0
	for total < len(buffer) {
		offer, code := m.device.Next(direction, buffer[total:])
		if code == usb.Stall {
			return usb.Result{Bytes: total, Status: usb.Stall}, usb.OK
		}
		if code != usb.OK {
			return usb.Result{Bytes: total}, code
		}
		n := len(offer.Buffer)
		if code = m.device.Complete(
			offer.Token,
			usb.Result{Bytes: n},
		); code != usb.OK {
			return usb.Result{Bytes: total}, code
		}
		total += n
		if offer.Status {
			if m.tamperTag {
				buffer[4] ^= 1
			}
			if m.tamperResidue || m.phaseResidue {
				binary.LittleEndian.PutUint32(buffer[8:12], 0xffffffff)
			}
			return usb.Result{Bytes: total}, usb.OK
		}
		if direction == DataIn && n%64 != 0 {
			break
		}
	}
	return usb.Result{Bytes: total}, usb.OK
}

func mustCode(t *testing.T, got, want usb.Code) {
	t.Helper()
	if got != want {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestThirteenBOTCasesPreserveRelevantBytesAndRecovery(t *testing.T) {
	for _, tc := range []struct {
		caseNumber             uint8
		host, device           Direction
		hostBytes, deviceBytes int
		status                 Status
		residue                uint32
	}{
		{1, DataNone, DataNone, 0, 0, Passed, 0},
		{2, DataNone, DataIn, 0, 8, PhaseError, 0},
		{3, DataNone, DataOut, 0, 8, PhaseError, 0},
		{4, DataIn, DataNone, 16, 0, Passed, 16},
		{5, DataIn, DataIn, 16, 8, Passed, 8},
		{6, DataIn, DataIn, 8, 8, Passed, 0},
		{7, DataIn, DataIn, 8, 16, PhaseError, 0},
		{8, DataIn, DataOut, 8, 8, PhaseError, 8},
		{9, DataOut, DataNone, 16, 0, Passed, 16},
		{10, DataOut, DataIn, 8, 8, PhaseError, 8},
		{11, DataOut, DataOut, 16, 8, Passed, 8},
		{12, DataOut, DataOut, 8, 8, Passed, 0},
		{13, DataOut, DataOut, 8, 16, PhaseError, 0},
	} {
		t.Run(string(rune('A'+tc.caseNumber)), func(t *testing.T) {
			m := newModelLink(t, Plan{tc.device, uint64(tc.deviceBytes)})
			var client Client
			mustCode(t, client.Init(m, 0), usb.OK)
			payload := make([]byte, tc.hostBytes)
			result, c := client.Execute(0, tc.host, []byte{0}, payload)
			mustCode(t, c, usb.OK)
			if result.Status != tc.status || result.Residue != tc.residue ||
				m.device.Snapshot().Case != tc.caseNumber {
				t.Fatal(tc, result, m.device.Snapshot())
			}
			if m.device.Snapshot().State != Ready || m.pipes.in || m.pipes.out {
				t.Fatal("host failed to synchronize", m.device.Snapshot())
			}
			if tc.status == PhaseError {
				if m.commands.abort != 1 || m.commands.finish != 0 {
					t.Fatal("phase error committed command", m.commands)
				}
			} else if m.commands.finish != 1 || m.commands.abort != 0 {
				t.Fatal(m.commands)
			}
			if tc.caseNumber == 11 && m.commands.written != 8 {
				t.Fatal("excess OUT reached media", m.commands.written)
			}
			if tc.caseNumber == 5 && (result.Relevant != 8 || payload[7] != 8) {
				t.Fatal("lost relevant IN data", result, payload)
			}
		})
	}
}

func TestInvalidCBWNeedsOrderedResetRecovery(t *testing.T) {
	m := newModelLink(t, Plan{})
	mustCode(t, m.device.ReceiveCBW(make([]byte, CBWSize)), usb.Malformed)
	if !m.pipes.in || !m.pipes.out {
		t.Fatal("invalid CBW did not halt both pipes")
	}
	mustCode(t, m.device.ClearHalt(DataIn), usb.OK)
	mustCode(t, m.device.ClearHalt(DataOut), usb.OK)
	if m.device.Snapshot().State != Recovery {
		t.Fatal("clear alone unlocked recovery")
	}
	mustCode(t, m.device.ResetTransport(), usb.OK)
	mustCode(t, m.device.ClearHalt(DataOut), usb.OK)
	mustCode(t, m.device.ClearHalt(DataIn), usb.OK)
	if m.device.Snapshot().State != Recovery {
		t.Fatal("wrong recovery order was accepted")
	}
	mustCode(t, m.device.ClearHalt(DataOut), usb.OK)
	if m.device.Snapshot().State != Ready {
		t.Fatal(m.device.Snapshot())
	}
}

func TestResetDoesNotReuseUnretiredDataAndBusResetIsSeparate(t *testing.T) {
	m := newModelLink(t, Plan{DataIn, 8})
	var wire [CBWSize]byte
	mustCode(
		t,
		(CBW{Length: 8, Direction: DataIn, CDBLength: 1}).MarshalTo(wire[:]),
		usb.OK,
	)
	mustCode(t, m.device.ReceiveCBW(wire[:]), usb.OK)
	var data [8]byte
	offer, c := m.device.Next(DataIn, data[:])
	mustCode(t, c, usb.OK)
	m.pipes.abortFailure = true
	mustCode(t, m.device.ResetTransport(), usb.Busy)
	if _, c := m.device.Next(DataIn, data[:]); c != usb.Busy {
		t.Fatal("live offer reused", c)
	}
	m.pipes.abortFailure = false
	mustCode(t, m.device.ResetTransport(), usb.OK)
	mustCode(t, m.device.Complete(offer.Token, usb.Result{Bytes: 8}), usb.Stale)
	if m.device.Snapshot().State != Recovery {
		t.Fatal("class reset skipped clear-halt")
	}
	// A real modeled bus reset has already cleared native endpoint state.
	m.pipes.in, m.pipes.out = false, false
	mustCode(t, m.device.BusReset(), usb.OK)
	if m.device.Snapshot().State != Ready {
		t.Fatal("bus reset incorrectly required BOT recovery")
	}
}

func TestNativePartialOUTFailurePreservesMediaProgress(t *testing.T) {
	m := newModelLink(t, Plan{DataOut, 16})
	var wire [CBWSize]byte
	mustCode(
		t,
		(CBW{Length: 16, Direction: DataOut, CDBLength: 1}).MarshalTo(wire[:]),
		usb.OK,
	)
	mustCode(t, m.device.ReceiveCBW(wire[:]), usb.OK)
	var data [16]byte
	offer, c := m.device.Next(DataOut, data[:])
	mustCode(t, c, usb.OK)
	mustCode(
		t,
		m.device.Complete(
			offer.Token,
			usb.Result{Bytes: 5, Status: usb.Cancelled, Cause: -2},
		),
		usb.OK,
	)
	snap := m.device.Snapshot()
	if snap.Processed != 5 || snap.Transferred != 5 || snap.State != Recovery ||
		snap.LastError != usb.Cancelled ||
		snap.NativeCause != -2 ||
		m.commands.written != 5 {
		t.Fatal(
			"partial native OUT was discarded or called rollback",
			snap,
			m.commands,
		)
	}
}

func TestHostValidatesCSWAndIgnoresOnlyPhaseErrorResidue(t *testing.T) {
	for _, tag := range []bool{true, false} {
		m := newModelLink(t, Plan{DataIn, 8})
		m.tamperTag = tag
		m.tamperResidue = !tag
		var client Client
		mustCode(t, client.Init(m, 0), usb.OK)
		var payload [8]byte
		_, c := client.Execute(0, DataIn, []byte{0}, payload[:])
		mustCode(t, c, usb.Malformed)
		if m.pipes.clears != [2]int{1, 1} ||
			m.device.Snapshot().State != Ready {
			t.Fatal(
				"invalid CSW skipped Reset Recovery",
				m.pipes,
				m.device.Snapshot(),
			)
		}
	}
	m := newModelLink(t, Plan{DataIn, 8})
	m.phaseResidue = true
	var client Client
	mustCode(t, client.Init(m, 0), usb.OK)
	result, c := client.Execute(0, DataNone, []byte{0}, nil)
	mustCode(t, c, usb.OK)
	if result.Status != PhaseError || result.Residue != 0xffffffff {
		t.Fatal("phase residue was incorrectly validated", result)
	}
}

func TestINStagingCannotInventEarlyShortPacket(t *testing.T) {
	m := newModelLink(t, Plan{DataIn, 128})
	var wire [CBWSize]byte
	mustCode(
		t,
		(CBW{Length: 128, Direction: DataIn, CDBLength: 1}).MarshalTo(wire[:]),
		usb.OK,
	)
	mustCode(t, m.device.ReceiveCBW(wire[:]), usb.OK)
	var tiny [31]byte
	if _, c := m.device.Next(DataIn, tiny[:]); c != usb.ShortBuffer {
		t.Fatal(c)
	}
	var packet [64]byte
	offer, c := m.device.Next(DataIn, packet[:])
	mustCode(t, c, usb.OK)
	if offer.Buffer[0] != 1 || len(offer.Buffer) != 64 {
		t.Fatal("rejected staging advanced command", offer)
	}
	mustCode(t, m.device.Complete(offer.Token, usb.Result{Bytes: 64}), usb.OK)
	if m.device.Snapshot().State != Data {
		t.Fatal("full packet prematurely ended data")
	}
}
