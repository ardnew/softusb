package simulator

import (
	"encoding/binary"
	"errors"
	"time"

	"github.com/ardnew/softusb/host"
	"github.com/ardnew/softusb/usb"
)

const (
	endpointWireSize = 21
	claimWireSize    = 24
	controlPrefix    = 12
	resultPrefix     = 16
	packetWireSize   = 13
)

// Limits are startup capacities. Zero values are rejected; use [DefaultLimits]
// and change only fields whose resulting frame/memory bounds remain valid.
type Limits struct {
	MaxFrame     uint32
	MaxPayload   uint32
	MaxPackets   uint16
	MaxClaims    uint16
	MaxEndpoints uint16
	NativeUnits  uint32
	PollInterval time.Duration
}

func DefaultLimits() Limits {
	return Limits{
		MaxFrame: 1 << 20, MaxPayload: 1 << 18, MaxPackets: 64,
		MaxClaims: 16, MaxEndpoints: 64, NativeUnits: 128,
		PollInterval: 5 * time.Millisecond,
	}
}

func (l Limits) validate() error {
	payloadValid := l.MaxPayload > 0 && l.MaxPayload <= 1<<20
	packetsValid := l.MaxPackets > 0 && l.MaxPackets <= 4096
	resourcesValid := l.MaxClaims > 0 && l.MaxEndpoints > 0 && l.NativeUnits > 0
	if !payloadValid || !packetsValid || !resourcesValid ||
		l.PollInterval <= 0 {
		return errors.New("simulator: invalid zero or out-of-range limit")
	}
	packetBytes := uint64(l.MaxPackets) * packetWireSize
	need := uint64(l.MaxPayload) + resultPrefix + 2 + packetBytes
	if uint64(l.MaxFrame) < need || l.MaxFrame > 2<<20 {
		return errors.New(
			"simulator: frame bound cannot contain configured transfer",
		)
	}
	return nil
}

// EventKind separates a terminal native result from proof that native access
// and copyback have retired. [EventSource.NextEvent] must be nonblocking and be
// called only by the server's single owner event pump.
type EventKind uint8

const (
	EventResult EventKind = iota + 1
	EventRetired
)

// Event is one native event marshalled to the simulator owner.
type Event struct {
	Kind   EventKind
	Token  usb.Token
	Result usb.Result
}

// EventSource exposes nonblocking native events. The result and retirement
// must be distinct events; the server never releases a lease on acceptance or
// on a result alone.
type EventSource interface {
	NextEvent() (Event, bool)
}

// ControlForwarder forwards a complete endpoint-zero transaction to the
// device-side control implementation. data has SETUP.Length bytes: OUT contents
// are input; IN storage is output. The returned byte count may be partial even
// when status is not [usb.OK].
type ControlForwarder interface {
	Control(
		setup usb.Setup,
		data []byte,
	) (bytes int, status usb.Code, cause int64)
}

// ClaimAuthority provides the explicit device-side interface authority around
// [host.State]'s generation-bound claim bookkeeping.
type ClaimAuthority interface {
	Claim(number, alternate uint8) usb.Code
	Release(number, alternate uint8) usb.Code
}

// ServerConfig combines an immutable USB descriptor image with a host driver
// and the endpoint-zero/interface authority that the remote client uses.
type ServerConfig struct {
	Image   usb.Image
	Driver  host.Driver
	Events  EventSource
	Control ControlForwarder
	Claims  ClaimAuthority
	Limits  Limits
}

// ClaimHandle is a wire-safe copy of host's generation-bound claim identity.
type ClaimHandle struct {
	Attachment usb.AttachmentID
	Slot       uint32
	Generation uint64
}

// ClaimSet.Endpoints borrows the Client's endpoint storage until its next
// Claim.
type ClaimSet struct {
	Handle    ClaimHandle
	Endpoints []usb.EndpointID
}

// Submission reports whether the native host accepted the request. Acceptance
// is not a terminal result; WaitTransfer is required for accepted submissions.
type Submission struct {
	Sequence uint64
	Accepted bool
	Status   usb.Code
}

// TransferResult preserves partial bytes, terminal status/cause, and per-packet
// outcomes. Packets borrows dst supplied to WaitTransfer.
type TransferResult struct {
	Bytes         int
	Status        usb.Code
	Cause         int64
	StopRequested bool
	Packets       []usb.PacketResult
}

func marshalEndpoint(dst []byte, id usb.EndpointID) {
	binary.LittleEndian.PutUint16(dst[0:2], id.Attachment.Domain)
	binary.LittleEndian.PutUint16(dst[2:4], id.Attachment.Slot)
	binary.LittleEndian.PutUint64(dst[4:12], id.Attachment.Generation)
	binary.LittleEndian.PutUint64(dst[12:20], id.Epoch)
	dst[20] = byte(id.Address)
}

func unmarshalEndpoint(src []byte) (usb.EndpointID, bool) {
	if len(src) < endpointWireSize {
		return usb.EndpointID{}, false
	}
	id := usb.EndpointID{
		Attachment: usb.AttachmentID{
			Domain:     binary.LittleEndian.Uint16(src[0:2]),
			Slot:       binary.LittleEndian.Uint16(src[2:4]),
			Generation: binary.LittleEndian.Uint64(src[4:12]),
		},
		Epoch:   binary.LittleEndian.Uint64(src[12:20]),
		Address: usb.EndpointAddress(src[20]),
	}
	return id, id.Valid()
}

func marshalClaim(dst []byte, c ClaimHandle) {
	binary.LittleEndian.PutUint16(dst[0:2], c.Attachment.Domain)
	binary.LittleEndian.PutUint16(dst[2:4], c.Attachment.Slot)
	binary.LittleEndian.PutUint64(dst[4:12], c.Attachment.Generation)
	binary.LittleEndian.PutUint32(dst[12:16], c.Slot)
	binary.LittleEndian.PutUint64(dst[16:24], c.Generation)
}

func unmarshalClaim(src []byte) (ClaimHandle, bool) {
	if len(src) < claimWireSize {
		return ClaimHandle{}, false
	}
	c := ClaimHandle{
		Attachment: usb.AttachmentID{
			Domain:     binary.LittleEndian.Uint16(src[0:2]),
			Slot:       binary.LittleEndian.Uint16(src[2:4]),
			Generation: binary.LittleEndian.Uint64(src[4:12]),
		},
		Slot:       binary.LittleEndian.Uint32(src[12:16]),
		Generation: binary.LittleEndian.Uint64(src[16:24]),
	}
	return c, c.Attachment.Valid() && c.Generation != 0
}

func fromHostClaim(c host.Claim) ClaimHandle {
	return ClaimHandle{
		Attachment: c.Attachment,
		Slot:       c.Slot,
		Generation: c.Generation,
	}
}

func validCode(c usb.Code) bool { return c <= usb.MissedService }
