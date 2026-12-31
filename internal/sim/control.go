package sim

import (
	"github.com/ardnew/softusb/device"
	"github.com/ardnew/softusb/usb"
)

// ControlEndpoint is a virtual physical endpoint record. Halt/toggle/activation
// are actual simulator state, independently observable from Engine snapshots.
type ControlEndpoint struct {
	Interface            uint8
	Descriptor           usb.EndpointDescriptor
	Enabled, Halt, Data1 bool
}

// ControlHardware is a deterministic [device.Hardware] with atomic preparation,
// fault-injected partial installation/rollback and explicit EP0 native leases.
// It does not represent a hardware-qualified adapter.
type ControlHardware struct {
	Current, proposed, previous                          [16]ControlEndpoint
	Configuration                                        uint8
	proposedConfiguration, previousConfiguration         uint8
	Address                                              uint8
	FrameNumber                                          uint16
	TestSelector                                         uint8
	TestModes                                            uint8
	PrepareError, CommitError, RollbackError, AbortError usb.Code
	Prepared                                             bool
	AbortCount, CommitCount, ToggleRestarts              uint32
	Pending                                              device.Packet
	NativePending                                        bool
}

func controlIndex(a usb.EndpointAddress) int {
	n := int(a.Number()) * 2
	if a.Direction() == usb.In {
		n++
	}
	return n
}

func (h *ControlHardware) AbortControl() usb.Code {
	if h.AbortError != usb.OK {
		return h.AbortError
	}
	h.Pending = device.Packet{}
	h.NativePending = false
	h.AbortCount++
	return usb.OK
}

// ResetController models a bus-master reset, independently proving retirement
// even when the ordinary flush failed. It is not a physical recovery fallback.
func (h *ControlHardware) ResetController() {
	h.Pending = device.Packet{}
	h.NativePending = false
	h.Prepared = false
	h.Configuration = 0
	h.Address = 0
	h.TestSelector = 0
	clear(h.Current[:])
	clear(h.proposed[:])
	clear(h.previous[:])
	h.AbortError = usb.OK
	h.PrepareError = usb.OK
	h.CommitError = usb.OK
	h.RollbackError = usb.OK
}

func (h *ControlHardware) Prepare(a device.Activation) usb.Code {
	if h.Prepared {
		return usb.Busy
	}
	if h.PrepareError != usb.OK {
		return h.PrepareError
	}
	if a.Scope != device.SelectConfiguration &&
		a.Scope != device.SelectInterface {
		return usb.Malformed
	}
	if a.Configuration == 0 &&
		(len(a.Endpoints) != 0 || a.Scope != device.SelectConfiguration) {
		return usb.Malformed
	}
	var seen [16]bool
	if a.Scope == device.SelectConfiguration {
		clear(h.proposed[:])
	} else {
		h.proposed = h.Current
		for n := range h.proposed {
			if h.proposed[n].Interface == a.Interface {
				h.proposed[n] = ControlEndpoint{}
			}
		}
	}
	for _, endpoint := range a.Endpoints {
		d := endpoint.Descriptor
		if !d.Address.Valid() || d.Address.Number() == 0 {
			return usb.Malformed
		}
		if d.Address.Number() > 7 {
			return usb.Unsupported
		}
		n := controlIndex(d.Address)
		if seen[n] {
			return usb.Malformed
		}
		seen[n] = true
		if a.Scope == device.SelectInterface &&
			endpoint.Interface != a.Interface {
			old := h.Current[n]
			if !old.Enabled || old.Interface != endpoint.Interface ||
				old.Descriptor != d {
				return usb.Malformed
			}
		} else {
			h.proposed[n] = ControlEndpoint{
				Interface:  endpoint.Interface,
				Descriptor: d,
				Enabled:    true,
			}
		}
	}
	if a.Scope == device.SelectInterface {
		for n, current := range h.Current {
			if current.Enabled && current.Interface != a.Interface && !seen[n] {
				return usb.Malformed
			}
		}
	}
	h.proposedConfiguration = a.Configuration
	h.Prepared = true
	return usb.OK
}

func (h *ControlHardware) Commit() usb.Code {
	if !h.Prepared {
		return usb.InvalidState
	}
	h.previous = h.Current
	h.previousConfiguration = h.Configuration
	// Installation occurs before successful Status, including an injected
	// partial failure. Rollback is responsible for restoring this independently
	// held state.
	h.Current = h.proposed
	h.Configuration = h.proposedConfiguration
	if h.CommitError != usb.OK {
		return h.CommitError
	}
	h.Prepared = false
	h.CommitCount++
	return usb.OK
}

func (h *ControlHardware) Rollback() usb.Code {
	if h.RollbackError != usb.OK {
		return h.RollbackError
	}
	if !h.Prepared {
		return usb.InvalidState
	}
	h.Current = h.previous
	h.Configuration = h.previousConfiguration
	h.Prepared = false
	return usb.OK
}

func (h *ControlHardware) SetAddress(address uint8) usb.Code {
	if address > 127 {
		return usb.Malformed
	}
	h.Address = address
	return usb.OK
}

func (h *ControlHardware) SetHalt(
	address usb.EndpointAddress,
	halted bool,
) usb.Code {
	if !address.Valid() || address.Number() > 7 {
		return usb.Malformed
	}
	endpoint := &h.Current[controlIndex(address)]
	if !endpoint.Enabled ||
		endpoint.Descriptor.TransferType() == usb.Isochronous {
		return usb.Unsupported
	}
	endpoint.Halt = halted
	if !halted {
		endpoint.Data1 = false
		h.ToggleRestarts++
	}
	return usb.OK
}

func (h *ControlHardware) Halted(address usb.EndpointAddress) (bool, usb.Code) {
	if !address.Valid() || address.Number() > 7 {
		return false, usb.Malformed
	}
	if address.Number() == 0 {
		return false, usb.OK
	}
	endpoint := &h.Current[controlIndex(address)]
	if !endpoint.Enabled {
		return false, usb.Unsupported
	}
	return endpoint.Halt, usb.OK
}

func (h *ControlHardware) Frame(
	address usb.EndpointAddress,
) (uint16, usb.Code) {
	if !address.Valid() || address.Number() > 7 {
		return 0, usb.Malformed
	}
	endpoint := &h.Current[controlIndex(address)]
	if !endpoint.Enabled ||
		endpoint.Descriptor.TransferType() != usb.Isochronous {
		return 0, usb.Unsupported
	}
	return h.FrameNumber & 0x7ff, usb.OK
}

func (h *ControlHardware) TestModeSupported(selector uint8) bool {
	return selector >= 1 && selector <= 5 && h.TestModes&(1<<selector) != 0
}

func (h *ControlHardware) TestMode(selector uint8) usb.Code {
	if !h.TestModeSupported(selector) {
		return usb.Unsupported
	}
	h.TestSelector = selector
	return usb.OK
}

func (h *ControlHardware) Issue(packet device.Packet) usb.Code {
	if h.NativePending {
		return usb.Busy
	}
	h.Pending = packet
	h.NativePending = true
	return usb.OK
}

// Retire copies an OUT packet at the native completion boundary and releases
// the native borrow before the caller is permitted to notify Engine.Complete.
func (h *ControlHardware) Retire(
	token device.StageToken,
	out []byte,
) (int, usb.Code) {
	if !h.NativePending || h.Pending.Token != token {
		return 0, usb.Stale
	}
	packet := h.Pending
	actual := len(packet.Data)
	if packet.Stage == device.DataStageOUT {
		if len(out) > len(packet.Data) {
			return 0, usb.Malformed
		}
		actual = copy(packet.Data, out)
	} else if len(out) != 0 {
		return 0, usb.Malformed
	}
	h.Pending = device.Packet{}
	h.NativePending = false
	return actual, usb.OK
}

// ControlPeer is a virtual USB host consuming stage packets, not a codec echo.
// Now is in microseconds as required by Engine; Delay is per native retirement.
type ControlPeer struct {
	Engine                             *device.Engine
	Hardware                           *ControlHardware
	Now, Delay                         uint64
	INPackets, OUTPackets, ZeroPackets uint32
	StatusPackets                      uint32
}

func (p *ControlPeer) Exchange(
	setup usb.Setup,
	out, in []byte,
	status usb.Code,
) (int, usb.Code) {
	if p.Engine == nil || p.Hardware == nil {
		return 0, usb.InvalidState
	}
	if _, c := p.Engine.Setup(setup, p.Now); c != usb.OK {
		return 0, c
	}
	received, sent, dataPackets := 0, 0, 0
	for {
		stage := p.Engine.Snapshot().Stage
		if stage == device.Idle {
			return received, usb.OK
		}
		if stage == device.Stalled {
			return received, usb.Stall
		}
		if stage == device.Faulted {
			return received, usb.AdapterFault
		}
		if stage == device.Recovering {
			return received, usb.OK
		}
		packet, c := p.Engine.Next(p.Now)
		if c != usb.OK {
			return received, c
		}
		if c = p.Hardware.Issue(packet); c != usb.OK {
			return received, c
		}
		if c = p.Engine.Ready(packet.Token, p.Now); c != usb.OK {
			return received, c
		}
		var payload []byte
		switch packet.Stage {
		case device.DataStageIN:
			if packet.Data1 != (dataPackets%2 == 0) {
				return received, usb.IOFailure
			}
			dataPackets++
			if len(in)-received < len(packet.Data) {
				return received, usb.ShortBuffer
			}
			received += copy(in[received:], packet.Data)
			p.INPackets++
			if len(packet.Data) == 0 {
				p.ZeroPackets++
			}

		case device.DataStageOUT:
			if packet.Data1 != (dataPackets%2 == 0) {
				return received, usb.IOFailure
			}
			dataPackets++
			size := len(packet.Data)
			if size > len(out)-sent {
				size = len(out) - sent
			}
			payload = out[sent : sent+size]
			sent += size
			p.OUTPackets++

		case device.StatusStageIN, device.StatusStageOUT:
			if !packet.Data1 {
				return received, usb.IOFailure
			}
			p.StatusPackets++
			if len(packet.Data) != 0 {
				return received, usb.AdapterFault
			}

		default:
			return received, usb.AdapterFault

		}
		p.Now += p.Delay
		actual, c := p.Hardware.Retire(packet.Token, payload)
		if c != usb.OK {
			return received, c
		}
		result := usb.OK
		if packet.Stage == device.StatusStageIN ||
			packet.Stage == device.StatusStageOUT {
			result = status
		}
		if c = p.Engine.Complete(
			packet.Token,
			result,
			actual,
			p.Now,
		); c != usb.OK {
			return received, c
		}
	}
}
