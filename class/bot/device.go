package bot

import "github.com/ardnew/softusb/usb"

// Pipes owns actual endpoint HALT/toggle and native bulk lifetime. Clearing a
// HALT must restart its data toggle. Abort returns OK only after native access
// and copyback have ended; it does not clear HALT or undo media writes.
type Pipes interface {
	SetHalt(Direction, bool) usb.Code
	Abort() usb.Code
}

type State uint8

const (
	Ready State = iota
	Data
	StatusReady
	Recovery
)

// Offer borrows its buffer until Complete or a successful native Abort. Call
// Complete only after native retirement/copyback, using the actual partial
// result. A successful [CSW] offer is not sent until its Complete succeeds.
type Offer struct {
	Token     uint64
	Direction Direction
	Buffer    []byte
	Status    bool
}

type Snapshot struct {
	State                            State
	Case                             uint8
	Tag                              uint32
	Expected, Transferred, Processed uint32
	Status                           Status
	HaltIN, HaltOUT                  bool
	Pending                          bool
	LastError                        usb.Code
	NativeCause                      int64
}

// Limits supplies confirmed bulk endpoint geometry, not a bandwidth claim.
type Limits struct {
	MaxLUN                    uint8
	INMaxPacket, OUTMaxPacket uint16
}

// Device implements BOT 1.0's thirteen cases with bounded caller storage. It
// sends relevant IN data without padding and stalls IN when it ends short;
// excess OUT data is accepted/discarded, never passed to the command backend.
// One owner must serialize CBWs, offers, results, and control/reset operations.
// The native owner arms a [CBW] read only in Ready and delivers its complete
// short-packet transfer to ReceiveCBW; USB packet segmentation is not a [CBW].
type Device struct {
	commands            Commands
	pipes               Pipes
	maxLUN              uint8
	packetIN, packetOUT uint16
	state               State
	command             CBW
	caseNumber          uint8
	target              uint32
	wire, processed     uint32
	status              Status
	phase, shortCommand bool
	commandLive         bool
	haltedIN, haltedOUT bool
	resetStep           uint8
	serial              uint64
	pending             Offer
	last                usb.Code
	cause               int64
	initialized         bool
}

func (d *Device) Init(commands Commands, pipes Pipes, limits Limits) usb.Code {
	if d.initialized && (d.state != Ready || d.pending.Token != 0) {
		return usb.Busy
	}
	if commands == nil || pipes == nil || limits.MaxLUN > 15 ||
		!validBulkPacket(
			limits.INMaxPacket,
		) || !validBulkPacket(limits.OUTMaxPacket) {
		return usb.Malformed
	}
	serial := d.serial
	*d = Device{
		commands: commands, pipes: pipes, maxLUN: limits.MaxLUN,
		packetIN: limits.INMaxPacket, packetOUT: limits.OUTMaxPacket,
		serial: serial, initialized: true,
	}
	return usb.OK
}

func (d *Device) ReceiveCBW(wire []byte) usb.Code {
	if !d.initialized {
		return usb.InvalidState
	}
	if d.state != Ready || d.pending.Token != 0 {
		return usb.Busy
	}
	command, c := DecodeCBW(wire)
	if c != usb.OK || command.LUN > d.maxLUN {
		if c := d.recover(usb.Malformed, 0); c != usb.OK {
			return c
		}
		return usb.Malformed
	}
	plan, c := d.commands.Prepare(command.LUN, command.CDB[:command.CDBLength])
	if c != usb.OK {
		if recovery := d.recover(c, 0); recovery != usb.OK {
			return recovery
		}
		return c
	}
	d.commandLive = true
	if plan.Direction > DataOut ||
		(plan.Direction == DataNone && plan.Bytes != 0) {
		return d.recover(usb.AdapterFault, 0)
	}
	if plan.Bytes == 0 {
		plan.Direction = DataNone
	}
	d.command = command
	d.wire, d.processed, d.target = 0, 0, 0
	d.phase, d.shortCommand = false, false
	d.status, d.last, d.cause = Passed, usb.OK, 0
	d.state = Data
	switch command.Direction {
	case DataNone:
		d.caseNumber = 1
		if plan.Direction == DataIn {
			d.caseNumber, d.phase = 2, true
		}
		if plan.Direction == DataOut {
			d.caseNumber, d.phase = 3, true
		}
		return d.endData()
	case DataIn:
		switch plan.Direction {
		case DataNone:
			d.caseNumber = 4
		case DataOut:
			d.caseNumber, d.phase = 8, true
		case DataIn:
			d.target = command.Length
			switch {
			case uint64(command.Length) > plan.Bytes:
				d.caseNumber, d.target = 5, uint32(plan.Bytes)
			case uint64(command.Length) == plan.Bytes:
				d.caseNumber = 6
			default:
				d.caseNumber, d.phase = 7, true
			}
		}
		if d.target == 0 {
			return d.endData()
		}
	case DataOut:
		switch plan.Direction {
		case DataNone:
			d.caseNumber = 9
		case DataIn:
			d.caseNumber, d.phase = 10, true
		case DataOut:
			d.target = command.Length
			switch {
			case uint64(command.Length) > plan.Bytes:
				d.caseNumber, d.target = 11, uint32(plan.Bytes)
			case uint64(command.Length) == plan.Bytes:
				d.caseNumber = 12
			default:
				d.caseNumber, d.phase = 13, true
			}
		}
	}
	return usb.OK
}

// Next prepares one data or [CSW] transfer. IN command data is filled before
// native acceptance, but relevant-byte accounting advances only on Complete.
// OUT command writes happen only after native Complete and copyback.
func (d *Device) Next(direction Direction, buffer []byte) (Offer, usb.Code) {
	if !d.initialized {
		return Offer{}, usb.InvalidState
	}
	if direction != DataIn && direction != DataOut {
		return Offer{}, usb.Malformed
	}
	if d.pending.Token != 0 {
		return Offer{}, usb.Busy
	}
	if (direction == DataIn && d.haltedIN) ||
		(direction == DataOut && d.haltedOUT) {
		return Offer{}, usb.Stall
	}
	if d.state == Recovery || d.state == Ready {
		return Offer{}, usb.InvalidState
	}
	if d.serial == ^uint64(0) {
		return Offer{}, usb.Exhausted
	}
	status := d.state == StatusReady
	if status {
		if direction != DataIn {
			return Offer{}, usb.InvalidState
		}
		if len(buffer) < CSWSize {
			return Offer{}, usb.ShortBuffer
		}
		c := (CSW{
			Tag: d.command.Tag, Residue: d.command.Length - d.processed,
			Status: d.status,
		}).MarshalTo(buffer)
		if c != usb.OK {
			return Offer{}, c
		}
		buffer = buffer[:CSWSize:CSWSize]
	} else {
		if direction != d.command.Direction {
			return Offer{}, usb.InvalidState
		}
		if len(buffer) == 0 {
			return Offer{}, usb.ShortBuffer
		}
		remaining := d.command.Length - d.wire
		if direction == DataIn {
			remaining = d.target - d.processed
		}
		if uint64(len(buffer)) > uint64(remaining) {
			buffer = buffer[:remaining]
		}
		packet := d.packetOUT
		if direction == DataIn {
			packet = d.packetIN
		}
		if uint64(len(buffer)) < uint64(remaining) {
			buffer = buffer[:len(buffer)-len(buffer)%int(packet)]
		}
		if len(buffer) == 0 {
			return Offer{}, usb.ShortBuffer
		}
		buffer = buffer[:len(buffer):len(buffer)]
		if direction == DataIn {
			n, c := d.commands.Read(buffer)
			if n < 0 || n > len(buffer) {
				return Offer{}, d.badCommand()
			}
			d.shortCommand = c != usb.OK || n < len(buffer)
			buffer = buffer[:n:n]
			if n == 0 {
				if c := d.endData(); c != usb.OK {
					return Offer{}, c
				}
				return d.Next(direction, buffer)
			}
		}
	}
	d.serial++
	d.pending = Offer{
		Token:     d.serial,
		Direction: direction,
		Buffer:    buffer,
		Status:    status,
	}
	return d.pending, usb.OK
}

// Complete consumes one retired native outcome. Native failure enters recovery
// without rewriting partial progress into cancellation or presumed rollback.
func (d *Device) Complete(token uint64, result usb.Result) usb.Code {
	if token == 0 || d.pending.Token != token {
		return usb.Stale
	}
	offer := d.pending
	if result.Bytes < 0 || result.Bytes > len(offer.Buffer) ||
		len(result.Packets) != 0 ||
		result.Status > usb.MissedService {
		return d.badCommand()
	}
	d.pending = Offer{}
	if offer.Status {
		if result.Status == usb.Stall {
			d.haltedIN = true
			return usb.OK
		}
		if result.Status != usb.OK || result.Bytes != CSWSize {
			reason := result.Status
			if reason == usb.OK {
				reason = usb.IOFailure
			}
			return d.recover(reason, result.Cause)
		}
		if d.status == PhaseError {
			return d.recover(usb.OK, 0)
		}
		d.state = Ready
		return usb.OK
	}
	d.wire += uint32(result.Bytes)
	if offer.Direction == DataIn {
		d.processed += uint32(result.Bytes)
	} else if !d.shortCommand && d.processed < d.target {
		n := result.Bytes
		if uint64(n) > uint64(d.target-d.processed) {
			n = int(d.target - d.processed)
		}
		written, c := d.commands.Write(offer.Buffer[:n])
		if written < 0 || written > n {
			return d.badCommand()
		}
		d.processed += uint32(written)
		d.shortCommand = c != usb.OK || written != n
	}
	if result.Status != usb.OK {
		return d.recover(result.Status, result.Cause)
	}
	if result.Bytes != len(offer.Buffer) {
		// A host ending OUT before its own CBW length is a phase mismatch.
		if offer.Direction == DataOut {
			d.phase = true
		} else {
			d.shortCommand = true
		}
		return d.endData()
	}
	if offer.Direction == DataIn &&
		(d.processed == d.target || d.shortCommand) {
		return d.endData()
	}
	if offer.Direction == DataOut && d.wire == d.command.Length {
		return d.endData()
	}
	return usb.OK
}

func (d *Device) endData() usb.Code {
	if d.commandLive {
		if d.phase {
			if c := d.commands.Abort(); c != usb.OK {
				return d.recover(c, 0)
			}
			d.status = PhaseError
		} else {
			status, c := d.commands.Finish()
			if c != usb.OK || status > Failed {
				return d.recover(usb.AdapterFault, 0)
			}
			d.status = status
			if d.shortCommand {
				d.status = Failed
			}
		}
		d.commandLive = false
	}
	d.state = StatusReady
	if d.command.Direction == DataIn && d.wire < d.command.Length {
		if c := d.halt(DataIn, true); c != usb.OK {
			if recovery := d.recover(c, 0); recovery != usb.OK {
				return recovery
			}
			return c
		}
	}
	return usb.OK
}

func (d *Device) badCommand() usb.Code {
	if c := d.recover(usb.AdapterFault, 0); c != usb.OK {
		return c
	}
	return usb.AdapterFault
}

func (d *Device) halt(direction Direction, halted bool) usb.Code {
	if c := d.pipes.SetHalt(direction, halted); c != usb.OK {
		d.last = c
		return c
	}
	if direction == DataIn {
		d.haltedIN = halted
	} else {
		d.haltedOUT = halted
	}
	return usb.OK
}

func (d *Device) recover(reason usb.Code, cause int64) usb.Code {
	d.state, d.resetStep, d.last, d.cause = Recovery, 0, reason, cause
	if d.pending.Token != 0 {
		if c := d.pipes.Abort(); c != usb.OK {
			return c
		}
		d.pending = Offer{}
	}
	if d.commandLive {
		if c := d.commands.Abort(); c != usb.OK {
			return c
		}
		d.commandLive = false
	}
	first := d.halt(DataIn, true)
	if c := d.halt(DataOut, true); first == usb.OK {
		first = c
	}
	return first
}

// ResetTransport is the class reset, not a bus reset. It preserves HALT and
// toggles, then requires confirmed Clear-IN followed by Clear-OUT recovery.
func (d *Device) ResetTransport() usb.Code {
	if !d.initialized {
		return usb.InvalidState
	}
	if c := d.pipes.Abort(); c != usb.OK {
		return c
	}
	d.pending = Offer{}
	if d.commandLive {
		if c := d.commands.Abort(); c != usb.OK {
			return c
		}
		d.commandLive = false
	}
	d.state, d.resetStep = Recovery, 1
	return usb.OK
}

// ClearHalt performs a real pipe clear/toggle restart and records its success.
// Clear operations before Reset or in the wrong order cannot unlock recovery.
func (d *Device) ClearHalt(direction Direction) usb.Code {
	if !d.initialized {
		return usb.InvalidState
	}
	if direction != DataIn && direction != DataOut {
		return usb.Malformed
	}
	if c := d.halt(direction, false); c != usb.OK {
		return c
	}
	if d.state == Recovery {
		if d.resetStep == 1 && direction == DataIn {
			d.resetStep = 2
		} else if d.resetStep == 2 && direction == DataOut {
			d.state, d.resetStep = Ready, 0
		}
	}
	return usb.OK
}

// BusReset observes an actual native bus reset, after native bulk retirement
// and the controller's clearing of endpoint HALT/toggle. It drives no signal.
func (d *Device) BusReset() usb.Code {
	if !d.initialized {
		return usb.InvalidState
	}
	if c := d.pipes.Abort(); c != usb.OK {
		return c
	}
	d.pending = Offer{}
	if d.commandLive {
		if c := d.commands.Abort(); c != usb.OK {
			return c
		}
		d.commandLive = false
	}
	d.state, d.resetStep, d.haltedIN, d.haltedOUT = Ready, 0, false, false
	d.last, d.cause = usb.OK, 0
	return usb.OK
}

func (d *Device) Snapshot() Snapshot {
	return Snapshot{
		State: d.state, Case: d.caseNumber, Tag: d.command.Tag,
		Expected: d.command.Length, Transferred: d.wire, Processed: d.processed,
		Status: d.status, HaltIN: d.haltedIN, HaltOUT: d.haltedOUT,
		Pending: d.pending.Token != 0, LastError: d.last, NativeCause: d.cause,
	}
}

func validBulkPacket(size uint16) bool {
	return size == 8 || size == 16 || size == 32 || size == 64 || size == 512
}
