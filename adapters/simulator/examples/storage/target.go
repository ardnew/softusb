package main

import (
	"github.com/ardnew/softusb/adapters/simulator"
	"github.com/ardnew/softusb/class"
	"github.com/ardnew/softusb/class/bot"
	"github.com/ardnew/softusb/class/scsi"
	"github.com/ardnew/softusb/device"
	"github.com/ardnew/softusb/usb"
)

// This target models USB transactions; it does not expose an OS USB device.
// Endpoint zero uses the same Chapter 9 owner as controller-backed devices.
type storageTarget struct {
	transport                           bot.Device
	pipes                               storagePipes
	control                             device.Engine
	handler                             class.BOT
	image                               usb.Image
	now                                 uint64
	address                             uint8
	configuration                       uint8
	proposed                            device.Activation
	endpoints                           [2]device.Endpoint
	interfaces, proposedInterfaces      [1]device.InterfaceSetting
	currentEndpoints, proposedEndpoints [2]device.Endpoint
	out, reply                          [256]byte
	halted                              [2]bool
	claimed                             bool
	event                               simulator.Event
	queued                              bool
}
type storagePipes struct{ target *storageTarget }

func (p *storagePipes) SetHalt(direction bot.Direction, halt bool) usb.Code {
	if direction != bot.DataIn && direction != bot.DataOut {
		return usb.Malformed
	}
	i := 0
	if direction == bot.DataOut {
		i = 1
	}
	p.target.halted[i] = halt
	return usb.OK
}

// All model transfers/copyback execute synchronously on the server owner.
func (p *storagePipes) Abort() usb.Code { return usb.OK }

func storageImage() usb.Image {
	return usb.Image{
		Speed: usb.Full,
		Device: []byte{
			18,
			usb.DescriptorDevice,
			0,
			2,
			0,
			0,
			0,
			64,
			0x34,
			0x12,
			0x79,
			0x56,
			0,
			1,
			0,
			0,
			0,
			1,
		},
		Configurations: [][]byte{{
			9, usb.DescriptorConfiguration, 32, 0, 1, 1, 0, 0x80, 50,
			9, usb.DescriptorInterface, 0, 0, 2, 8, 6, 0x50, 0,
			7, usb.DescriptorEndpoint, 0x01, 2, 64, 0, 0,
			7, usb.DescriptorEndpoint, 0x81, 2, 64, 0, 0,
		}},
		Languages: []byte{4, usb.DescriptorString, 9, 4},
	}
}

func newStorageTarget(
	commands *scsi.Device,
	maxLUN uint8,
) (*storageTarget, usb.Code) {
	t := &storageTarget{image: storageImage(), now: 20000}
	t.pipes.target = t
	if c := t.transport.Init(
		commands,
		&t.pipes,
		bot.Limits{MaxLUN: maxLUN, INMaxPacket: 64, OUTMaxPacket: 64},
	); c != usb.OK {
		return nil, c
	}
	t.handler = class.BOT{MaxLUN: maxLUN, ResetTransport: &t.transport}
	c := t.control.Init(t.image, &t.handler, t, device.Storage{
		OUT:                t.out[:],
		Reply:              t.reply[:],
		Interfaces:         t.interfaces[:],
		ProposedInterfaces: t.proposedInterfaces[:],
		Endpoints:          t.currentEndpoints[:],
		ProposedEndpoints:  t.proposedEndpoints[:],
	})
	if c != usb.OK {
		return nil, c
	}
	if c = t.control.Reset(t.image, 0); c != usb.OK {
		return nil, c
	}
	return t, usb.OK
}
func (t *storageTarget) AbortControl() usb.Code { return usb.OK }
func (t *storageTarget) Prepare(a device.Activation) usb.Code {
	if len(a.Endpoints) > len(t.endpoints) {
		return usb.ShortBuffer
	}
	if t.queued || t.transport.Snapshot().State != bot.Ready {
		return usb.Busy
	}
	for _, ep := range a.Endpoints {
		if ep.Interface != 0 ||
			(ep.Descriptor.Address != 0x01 && ep.Descriptor.Address != 0x81) {
			return usb.Unsupported
		}
	}
	copy(t.endpoints[:], a.Endpoints)
	a.Endpoints = t.endpoints[:len(a.Endpoints)]
	t.proposed = a
	return usb.OK
}

func (t *storageTarget) Commit() usb.Code {
	t.configuration = t.proposed.Configuration
	t.halted = [2]bool{}
	t.claimed = false
	return usb.OK
}

func (t *storageTarget) Rollback() usb.Code { t.proposed = device.Activation{}; return usb.OK }

func (t *storageTarget) SetAddress(
	address uint8,
) usb.Code {
	t.address = address
	return usb.OK
}

func (t *storageTarget) SetHalt(
	address usb.EndpointAddress,
	halt bool,
) usb.Code {
	direction := bot.DataOut
	if address == 0x81 {
		direction = bot.DataIn
	} else if address != 0x01 {
		return usb.Stall
	}
	if !halt {
		return t.transport.ClearHalt(direction)
	}
	return t.pipes.SetHalt(direction, true)
}

func (t *storageTarget) Halted(address usb.EndpointAddress) (bool, usb.Code) {
	switch address {
	case 0x81:
		return t.halted[0], usb.OK
	case 0x01:
		return t.halted[1], usb.OK
	}
	return false, usb.Stall
}

func (t *storageTarget) Frame(
	usb.EndpointAddress,
) (uint16, usb.Code) {
	return 0, usb.Unsupported
}

func (t *storageTarget) TestModeSupported(
	uint8,
) bool {
	return false
}

func (t *storageTarget) TestMode(
	uint8,
) usb.Code {
	return usb.Unsupported
}

func (t *storageTarget) Control(
	setup usb.Setup,
	data []byte,
) (int, usb.Code, int64) {
	t.now += 20000
	if _, c := t.control.Setup(setup, t.now); c != usb.OK {
		return 0, c, 0
	}
	n := 0
	for t.control.Snapshot().Stage != device.Idle {
		t.now++
		packet, c := t.control.Next(t.now)
		if c != usb.OK {
			return n, c, 0
		}
		if c = t.control.Ready(packet.Token, t.now); c != usb.OK {
			return n, c, 0
		}
		actual := len(packet.Data)
		switch packet.Stage {
		case device.DataStageIN:
			if actual > len(data)-n {
				return n, usb.ShortBuffer, 0
			}
			copy(data[n:], packet.Data)
			n += actual
		case device.DataStageOUT:
			if actual > len(data)-n {
				return n, usb.ShortBuffer, 0
			}
			copy(packet.Data, data[n:n+actual])
			n += actual
		}
		if c = t.control.Complete(
			packet.Token,
			usb.OK,
			actual,
			t.now,
		); c != usb.OK {
			return n, c, 0
		}
		if packet.Stage == device.StatusStageIN ||
			packet.Stage == device.StatusStageOUT {
			return n, usb.OK, 0
		}
	}
	return n, usb.OK, 0
}

func (t *storageTarget) Claim(number, alternate uint8) usb.Code {
	if t.configuration != 1 || number != 0 || alternate != 0 || t.claimed {
		return usb.InvalidState
	}
	t.claimed = true
	return usb.OK
}

func (t *storageTarget) Release(number, alternate uint8) usb.Code {
	if !t.claimed || number != 0 || alternate != 0 {
		return usb.Stale
	}
	t.claimed = false
	return usb.OK
}

func (t *storageTarget) NativeUnits(
	_ usb.EndpointID,
	_, packets int,
) (uint32, usb.Code) {
	if packets != 0 {
		return 0, usb.Unsupported
	}
	return 1, usb.OK
}

func (t *storageTarget) Submit(
	token usb.Token,
	endpoint usb.EndpointID,
	buffer []byte,
	packets int,
) usb.Code {
	if t.queued {
		return usb.Busy
	}
	if !t.claimed || packets != 0 {
		return usb.InvalidState
	}
	direction := bot.DataOut
	if endpoint.Address == 0x81 {
		direction = bot.DataIn
	} else if endpoint.Address != 0x01 {
		return usb.Unsupported
	}
	result := t.bulk(direction, buffer)
	t.event = simulator.Event{
		Kind:   simulator.EventResult,
		Token:  token,
		Result: result,
	}
	t.queued = true
	return usb.OK
}

func (t *storageTarget) bulk(
	direction bot.Direction,
	buffer []byte,
) usb.Result {
	i := 0
	if direction == bot.DataOut {
		i = 1
	}
	if t.halted[i] {
		return usb.Result{Status: usb.Stall}
	}
	if direction == bot.DataOut && t.transport.Snapshot().State == bot.Ready {
		c := t.transport.ReceiveCBW(buffer)
		// CBW validation follows receipt/ACK; invalid CBW halts the next
		// transfers.
		if c != usb.OK && c != usb.Malformed {
			return usb.Result{Status: c}
		}
		return usb.Result{Bytes: len(buffer)}
	}
	n := 0
	for n < len(buffer) {
		offer, c := t.transport.Next(direction, buffer[n:])
		if c != usb.OK {
			return usb.Result{Bytes: n, Status: c}
		}
		actual := len(offer.Buffer)
		if c = t.transport.Complete(
			offer.Token,
			usb.Result{Bytes: actual},
		); c != usb.OK {
			return usb.Result{Bytes: n, Status: c}
		}
		n += actual
		if offer.Status || (direction == bot.DataIn && actual%64 != 0) {
			break
		}
	}
	return usb.Result{Bytes: n}
}

func (t *storageTarget) Cancel(token usb.Token) usb.Code {
	if !t.queued || t.event.Token != token {
		return usb.Stale
	}
	// The operation already ran. A late stop cannot turn success into
	// cancellation.
	return usb.OK
}

func (t *storageTarget) NextEvent() (simulator.Event, bool) {
	if !t.queued {
		return simulator.Event{}, false
	}
	event := t.event
	if event.Kind == simulator.EventResult {
		t.event.Kind = simulator.EventRetired
	} else {
		t.event = simulator.Event{}
		t.queued = false
	}
	return event, true
}
