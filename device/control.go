// Package device defines controller-owned USB device control contracts.
// Managed functions share codecs/handlers, not this raw endpoint-zero engine.
package device

import "github.com/ardnew/softusb/usb"

type ReplyKind uint8

const (
	NoData ReplyKind = iota + 1
	DataIN
	DataOUT
)

// Reply.Data is an immutable borrowed IN response; OUT uses the engine's
// caller-provided receive storage and exact SETUP.Length. [NoData] operations
// must have been successfully applied before the handler returns.
type Reply struct {
	Kind ReplyKind
	Data []byte
}

// Handler handles routed class/vendor requests and interface descriptors.
// ControlOUT consumes exact data before successful Status; it must not retain
// the borrowed input. BusReset resets function state without endpoint-zero I/O.
// Unsupported rejects a request. No handler owns raw SETUP/Data/Status stages.
type Handler interface {
	Control(setup usb.Setup, scratch []byte) (Reply, usb.Code)
	ControlOUT(setup usb.Setup, data []byte) usb.Code
	BusReset() usb.Code
}

type (
	InterfaceSetting struct{ Number, Alternate uint8 }
	Endpoint         struct {
		Interface  uint8
		Descriptor usb.EndpointDescriptor
	}
)
type ActivationScope uint8

const (
	SelectConfiguration ActivationScope = iota + 1
	SelectInterface
)

// Activation is the complete proposed endpoint set. Scope identifies which
// native endpoints reset: all for configuration selection, only Interface for
// alternate selection. Unaffected interface leases/halt/toggles are preserved.
// Empty with configuration zero is unconfigured. Borrowed through commit or
// rollback; reserve every required native resource before reporting Prepare.
type Activation struct {
	Configuration uint8
	Endpoints     []Endpoint
	Scope         ActivationScope
	Interface     uint8
}

// Hardware implements synchronous action/retirement boundaries. The owner
// never holds a completion lock while invoking it. Prepare leaves prior active
// hardware intact. Failed Commit requires Rollback restoring prior native
// state;
// failed rollback faults the engine, never acknowledges software-only state.
// AbortControl returns OK only after every old EP0 native reference/copyback is
// quiescent. Endpoint halt clear includes actual hardware toggle restart.
// TestMode is physical USB2 test signaling, not a simulated success fallback.
type Hardware interface {
	AbortControl() usb.Code
	Prepare(Activation) usb.Code
	Commit() usb.Code
	Rollback() usb.Code
	SetAddress(uint8) usb.Code
	SetHalt(usb.EndpointAddress, bool) usb.Code
	Halted(usb.EndpointAddress) (bool, usb.Code)
	Frame(usb.EndpointAddress) (uint16, usb.Code)
	TestModeSupported(uint8) bool
	TestMode(uint8) usb.Code
}

// Storage is exclusively borrowed by Engine until disconnect and proven native
// retirement. Current and proposed arrays must not overlap. [Reply] scratch and
// OUT backing must not overlap DMA buffers still borrowed by the transport.
type Storage struct {
	OUT, Reply                     []byte
	Interfaces, ProposedInterfaces []InterfaceSetting
	Endpoints, ProposedEndpoints   []Endpoint
}

type Stage uint8

const (
	Idle Stage = iota
	DataStageIN
	DataStageOUT
	StatusStageIN
	StatusStageOUT
	Stalled
	Recovering
	Faulted
)

// StageToken rejects late native completions, including earlier packets within
// the same SETUP. Epoch changes on SETUP/reset/disconnect; Sequence per packet.
type StageToken struct {
	Epoch    uint64
	Sequence uint32
}

// Packet is a native stage borrow. Complete follows retirement and copyback.
// Data1 requests this packet's PID: DATA1 starts Data and toggles after each
// successful Data packet; Status is always DATA1. Native retry keeps that PID.
type Packet struct {
	Token StageToken
	Stage Stage
	Data  []byte
	Data1 bool
}

// Snapshot is the device's authoritative protocol state.
type Snapshot struct {
	Stage                   Stage
	Address, Configuration  uint8
	RemoteWakeup, Suspended bool
	Epoch                   uint64
	RecoveryUntil           uint64
}
