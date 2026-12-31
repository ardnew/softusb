// Package usb defines portable USB 2.0 wire and ownership contracts.
package usb

// Speed describes conventional USB signaling; zero is deliberately invalid.
type Speed uint8

const (
	Low Speed = iota + 1
	Full
	High
)

type TransferType uint8

const (
	Control TransferType = iota
	Isochronous
	Bulk
	Interrupt
)

type Direction uint8

const (
	Out Direction = 0
	In  Direction = 0x80
)

// EndpointAddress includes direction and the four-bit endpoint number.
type EndpointAddress uint8

func (a EndpointAddress) Direction() Direction { return Direction(a & 0x80) }
func (a EndpointAddress) Number() uint8        { return uint8(a & 15) }
func (a EndpointAddress) Valid() bool          { return a&0x70 == 0 }

// Code is a stable, allocation-free core error. Native causes belong in
// results.
type Code uint8

const (
	OK Code = iota
	ShortBuffer
	Malformed
	Unsupported
	Exhausted
	Stale
	Busy
	InvalidState
	AdapterFault
	Cancelled
	TimedOut
	Disconnected
	Stall
	IOFailure
	// MissedService is reported only from explicit native scheduling evidence.
	MissedService
)

func (c Code) Error() string {
	switch c {
	case OK:
		return "success"
	case ShortBuffer:
		return "short buffer"
	case Malformed:
		return "malformed USB data"
	case Unsupported:
		return "unsupported capability"
	case Exhausted:
		return "resource exhausted"
	case Stale:
		return "stale generation"
	case Busy:
		return "resource busy"
	case InvalidState:
		return "invalid state"
	case AdapterFault:
		return "adapter fault"
	case Cancelled:
		return "cancelled"
	case TimedOut:
		return "timed out"
	case Disconnected:
		return "disconnected"
	case Stall:
		return "endpoint stalled"
	case IOFailure:
		return "native I/O failure"
	case MissedService:
		return "missed service opportunity"
	default:
		return "unknown error"
	}
}
