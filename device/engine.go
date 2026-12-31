package device

import "github.com/ardnew/softusb/usb"

type Engine struct {
	image                                             usb.Image
	handler                                           Handler
	hw                                                Hardware
	mem                                               Storage
	snap                                              Snapshot
	setup                                             usb.Setup
	response                                          []byte
	offset, packetSize, interfaceCount, endpointCount int
	outstanding                                       bool
	token                                             StageToken
	seq                                               uint32
	deadline                                          uint64
	deadlineKind                                      uint8
	action, actionValue, actionTest                   uint8
	needZLP, zlpSent, initialized                     bool
	suspended, remoteWake, disconnected, dataToggle   bool
	resumeUntil, suspendStart                         uint64
	ready                                             bool
	outBudget                                         uint64
}

const (
	deadlineNone uint8 = iota
	deadlineIN
	deadlineStatus
	deadlineOUT
)

func (e *Engine) Init(
	image usb.Image,
	handler Handler,
	hardware Hardware,
	storage Storage,
) usb.Code {
	if e.outstanding {
		return usb.Busy
	}
	if e.initialized && !e.disconnected {
		return usb.Busy
	}
	if handler == nil || hardware == nil || image.Validate() != usb.OK {
		return usb.Malformed
	}
	if len(storage.Reply) < 2 {
		return usb.ShortBuffer
	}
	interfaceCapacity := min(
		len(storage.Interfaces),
		len(storage.ProposedInterfaces),
	)
	storage.Interfaces = storage.Interfaces[:interfaceCapacity]
	storage.ProposedInterfaces = storage.ProposedInterfaces[:interfaceCapacity]
	endpointCapacity := min(
		len(storage.Endpoints),
		len(storage.ProposedEndpoints),
	)
	storage.Endpoints = storage.Endpoints[:endpointCapacity]
	storage.ProposedEndpoints = storage.ProposedEndpoints[:endpointCapacity]
	e.image, e.handler, e.hw, e.mem = image, handler, hardware, storage
	clear(e.mem.OUT)
	clear(e.mem.Reply)
	clear(e.mem.Interfaces)
	clear(e.mem.ProposedInterfaces)
	clear(e.mem.Endpoints)
	clear(e.mem.ProposedEndpoints)
	e.snap = Snapshot{Stage: Idle, Epoch: e.snap.Epoch + 1}
	e.suspended = false
	e.disconnected = false
	e.dataToggle = true
	e.remoteWake = false
	e.resumeUntil = 0
	e.action = 0
	e.outstanding = false
	e.interfaceCount = 0
	e.endpointCount = 0
	e.initialized = true
	return usb.OK
}

func (e *Engine) Reset(image usb.Image, now uint64) usb.Code {
	if e.hw == nil || !e.initialized || e.disconnected {
		return usb.InvalidState
	}
	if c := e.hw.AbortControl(); c != usb.OK {
		e.snap.Stage = Faulted
		return c
	}
	if image.Validate() != usb.OK {
		e.snap.Stage = Faulted
		return usb.Malformed
	}
	if c := e.hw.SetAddress(0); c != usb.OK {
		e.snap.Stage = Faulted
		return c
	}
	e.resumeUntil = 0
	if c := e.hw.Prepare(Activation{Scope: SelectConfiguration}); c != usb.OK {
		e.snap.Stage = Faulted
		return c
	}
	if c := e.hw.Commit(); c != usb.OK {
		if e.hw.Rollback() != usb.OK {
			e.snap.Stage = Faulted
			return usb.AdapterFault
		}
		e.snap.Stage = Faulted
		return c
	}
	if c := e.handler.BusReset(); c != usb.OK {
		e.snap.Stage = Faulted
		return c
	}
	e.image = image
	e.snap.Address = 0
	e.snap.Configuration = 0
	e.snap.RemoteWakeup = false
	e.remoteWake = false
	e.suspended = false
	e.disconnected = false
	e.dataToggle = true
	e.snap.Epoch++
	e.snap.Stage = Recovering
	e.snap.RecoveryUntil = now + 10000
	e.outstanding = false
	e.action = 0
	e.deadlineKind = deadlineNone
	clear(e.mem.Interfaces)
	clear(e.mem.Endpoints)
	e.interfaceCount = 0
	e.endpointCount = 0
	return usb.OK
}

func (e *Engine) Disconnect(now uint64) usb.Code {
	_ = now
	if e.hw == nil || !e.initialized {
		return usb.InvalidState
	}
	if c := e.hw.AbortControl(); c != usb.OK {
		e.snap.Stage = Faulted
		return c
	}
	if c := e.hw.SetAddress(0); c != usb.OK {
		e.snap.Stage = Faulted
		return c
	}
	if c := e.hw.Prepare(Activation{Scope: SelectConfiguration}); c != usb.OK {
		e.snap.Stage = Faulted
		return c
	}
	if c := e.hw.Commit(); c != usb.OK {
		if e.hw.Rollback() != usb.OK {
			e.snap.Stage = Faulted
			return usb.AdapterFault
		}
		e.snap.Stage = Faulted
		return c
	}
	e.resumeUntil = 0
	e.snap.Epoch++
	e.outstanding = false
	e.action = 0
	e.deadlineKind = deadlineNone
	e.snap.Address = 0
	e.snap.Configuration = 0
	e.snap.RemoteWakeup = false
	e.remoteWake = false
	e.suspended = false
	e.disconnected = true
	e.snap.Stage = Idle
	clear(e.mem.Interfaces)
	clear(e.mem.Endpoints)
	e.interfaceCount = 0
	e.endpointCount = 0
	return usb.OK
}

func (e *Engine) Setup(s usb.Setup, now uint64) (uint64, usb.Code) {
	if e.hw == nil || !e.initialized || e.disconnected ||
		e.snap.Stage == Faulted {
		return e.snap.Epoch, usb.InvalidState
	}
	if e.suspended {
		return e.snap.Epoch, usb.Busy
	}
	if c := e.hw.AbortControl(); c != usb.OK {
		e.snap.Stage = Faulted
		return e.snap.Epoch, c
	}
	e.outstanding = false
	e.ready = false
	e.outBudget = 5000000
	wasRecovering := e.snap.Stage == Recovering
	e.snap.Epoch++
	e.seq = 0
	e.action = 0
	e.response = nil
	e.offset = 0
	e.deadlineKind = deadlineNone
	e.needZLP = false
	e.zlpSent = false
	e.dataToggle = true
	e.setup = s
	if now < e.resumeUntil {
		return e.snap.Epoch, usb.Busy
	}
	if wasRecovering && now < e.snap.RecoveryUntil {
		e.snap.Stage = Recovering
		return e.snap.Epoch, usb.Busy
	}
	e.snap.Stage = Idle
	c := e.dispatch(s, now)
	if c != usb.OK {
		if e.snap.Stage != Faulted {
			e.snap.Stage = Stalled
		}
		return e.snap.Epoch, c
	}
	return e.snap.Epoch, usb.OK
}

func (e *Engine) Next(now uint64) (Packet, usb.Code) {
	if e.suspended || now < e.resumeUntil {
		return Packet{}, usb.Busy
	}
	if e.outstanding {
		return Packet{}, usb.Busy
	}
	if c := e.Poll(now); c != usb.OK {
		return Packet{}, c
	}
	st := e.snap.Stage
	if st != DataStageIN && st != DataStageOUT && st != StatusStageIN &&
		st != StatusStageOUT {
		return Packet{}, usb.InvalidState
	}
	if (st == DataStageIN || st == DataStageOUT) && e.packetSize <= 0 {
		e.snap.Stage = Faulted
		return Packet{}, usb.InvalidState
	}
	e.ready = false
	e.seq++
	e.token = StageToken{Epoch: e.snap.Epoch, Sequence: e.seq}
	p := Packet{
		Token: e.token,
		Stage: st,
		Data1: st == StatusStageIN || st == StatusStageOUT || e.dataToggle,
	}
	switch st {
	case DataStageIN:
		n := len(e.response) - e.offset
		if n > e.packetSize {
			n = e.packetSize
		}
		if n < 0 {
			n = 0
		}
		if e.needZLP && e.offset == len(e.response) && !e.zlpSent {
			n = 0
			e.zlpSent = true
		}
		p.Data = e.response[e.offset : e.offset+n]
	case DataStageOUT:
		n := int(e.setup.Length) - e.offset
		if n > e.packetSize {
			n = e.packetSize
		}
		p.Data = e.mem.OUT[e.offset : e.offset+n]
	}
	e.outstanding = true
	return p, usb.OK
}

func (e *Engine) Complete(
	t StageToken,
	status usb.Code,
	actual int,
	now uint64,
) usb.Code {
	if !e.outstanding || t != e.token || t.Epoch != e.snap.Epoch {
		return usb.Stale
	}
	e.outstanding = false
	if e.snap.Stage == Faulted {
		e.outstanding = false
		e.action = 0
		e.deadlineKind = deadlineNone
		return status
	}
	if status != usb.OK {
		e.snap.Stage = Stalled
		e.action = 0
		e.deadlineKind = deadlineNone
		return status
	}
	if !e.ready {
		e.outstanding = true
		return usb.InvalidState
	}
	switch e.snap.Stage {
	case DataStageIN:
		n := len(e.response) - e.offset
		if n > e.packetSize {
			n = e.packetSize
		}
		if n < 0 {
			n = 0
		}
		if e.needZLP && e.offset == len(e.response) && e.zlpSent {
			n = 0
		}
		if actual != n {
			e.snap.Stage = Stalled
			e.action = 0
			e.deadlineKind = deadlineNone
			return usb.IOFailure
		}
		e.offset += n
		e.dataToggle = !e.dataToggle
		if e.needZLP && e.offset == len(e.response) && e.zlpSent {
			e.needZLP = false
			e.snap.Stage = StatusStageOUT
			e.startDeadline(now, deadlineStatus, 50000)
		} else if n < e.packetSize || e.offset >= len(e.response) && !e.needZLP {
			e.snap.Stage = StatusStageOUT
			e.startDeadline(now, deadlineStatus, 50000)
		} else {
			e.startDeadline(now, deadlineIN, 500000)
		}

	case DataStageOUT:
		n := min(int(e.setup.Length)-e.offset, e.packetSize)
		if actual != n {
			e.snap.Stage = Stalled
			e.action = 0
			e.deadlineKind = deadlineNone
			return usb.IOFailure
		}
		e.offset += n
		e.dataToggle = !e.dataToggle
		e.startDeadline(now, deadlineOUT, e.outBudget)
		if e.offset < int(e.setup.Length) {
			break
		}
		if code := e.handler.ControlOUT(
			e.setup,
			e.mem.OUT[:e.offset],
		); code != usb.OK {
			e.snap.Stage = Stalled
			e.action = 0
			e.deadlineKind = deadlineNone
			return code
		}
		e.snap.Stage = StatusStageIN
	case StatusStageIN, StatusStageOUT:
		if actual != 0 {
			e.snap.Stage = Stalled
			e.action = 0
			e.deadlineKind = deadlineNone
			return usb.IOFailure
		}
		if e.action == 1 {
			if c := e.hw.SetAddress(e.actionValue); c != usb.OK {
				e.snap.Stage = Faulted
				return c
			}
			e.snap.Address = e.actionValue
			e.snap.Stage = Recovering
			e.snap.RecoveryUntil = now + 2000
		}
		if e.action == 2 {
			if c := e.hw.TestMode(e.actionTest); c != usb.OK {
				e.snap.Stage = Faulted
				return c
			}
		}
		e.action = 0
		e.deadlineKind = deadlineNone
		if e.snap.Stage != Recovering {
			e.snap.Stage = Idle
		}

	default:
		return usb.InvalidState

	}
	return usb.OK
}

func (e *Engine) Poll(now uint64) usb.Code {
	if e.suspended || now < e.resumeUntil {
		return usb.OK
	}
	if e.snap.Stage == Recovering && now >= e.snap.RecoveryUntil {
		e.snap.Stage = Idle
	}
	if e.resumeUntil != 0 && now >= e.resumeUntil {
		e.resumeUntil = 0
		if e.snap.Stage != Recovering {
			e.snap.RecoveryUntil = 0
		}
	}
	if e.snap.Stage != Faulted &&
		e.deadlineKind != deadlineNone && now > e.deadline {
		if e.outstanding {
			if c := e.hw.AbortControl(); c != usb.OK {
				e.snap.Stage = Faulted
				return c
			}
			e.outstanding = false
			e.snap.Epoch++
		}
		e.snap.Stage = Stalled
		e.action = 0
		e.deadlineKind = deadlineNone
		return usb.TimedOut
	}
	return usb.OK
}

// Ready records when the native controller can actually transact this packet.
// Host pacing after this point is not device processing time (USB 9.2.6.4).
func (e *Engine) Ready(token StageToken, now uint64) usb.Code {
	if !e.outstanding || token != e.token || token.Epoch != e.snap.Epoch {
		return usb.Stale
	}
	if e.ready {
		return usb.InvalidState
	}
	if e.suspended || now < e.resumeUntil {
		return usb.Busy
	}
	if code := e.Poll(now); code != usb.OK {
		return code
	}
	if e.deadlineKind == deadlineOUT {
		e.outBudget = e.deadline - now
	}
	e.deadlineKind = deadlineNone
	e.ready = true
	return usb.OK
}

func (e *Engine) Snapshot() Snapshot {
	s := e.snap
	s.Suspended = e.suspended
	s.RemoteWakeup = e.remoteWake
	return s
}

func (e *Engine) SetSuspended(v bool, now uint64) usb.Code {
	if e.hw == nil || e.snap.Stage == Faulted {
		return usb.InvalidState
	}
	if !e.suspended && v {
		// Remove recovery time that a new suspension supersedes, not consumes.
		if now < e.resumeUntil && e.deadlineKind != deadlineNone {
			e.deadline -= e.resumeUntil - now
		}
		e.resumeUntil = 0
		e.suspendStart = now
	}
	if e.suspended && !v {
		if e.deadlineKind != deadlineNone {
			e.deadline += now - e.suspendStart + 10000
		}
		e.resumeUntil = now + 10000
		e.snap.RecoveryUntil = e.resumeUntil
	}
	e.suspended = v
	e.snap.Suspended = v
	return usb.OK
}

func (e *Engine) startDeadline(now uint64, k uint8, d uint64) {
	e.deadlineKind = k
	e.deadline = now + d
}

func (e *Engine) mps() int {
	d, c := usb.DecodeDeviceDescriptor(e.image.Device)
	if c != usb.OK {
		return 0
	}
	if e.image.Speed == usb.High {
		return 64
	}
	return int(d.MaxPacketSize0)
}
