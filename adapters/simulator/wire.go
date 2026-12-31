// Package simulator implements a bounded, versioned USB transport over TCP.
package simulator

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
)

const (
	WireVersion uint16 = 2
	HeaderSize         = 24
	wireMagic          = "SUSB"
)

var (
	ErrNeedMore       = errors.New("simulator: frame incomplete")
	ErrTruncatedFrame = errors.New("simulator: truncated frame")
	ErrFrameTooLarge  = errors.New("simulator: frame exceeds configured limit")
	ErrBadFrame       = errors.New("simulator: malformed frame")
	ErrBadVersion     = errors.New("simulator: unsupported wire version")
)

// MessageType is the operation encoded by one TCP frame.
type MessageType uint8

const (
	MessageHello MessageType = iota + 1
	MessageHelloAck
	MessageControl
	MessageControlResult
	MessageClaim
	MessageClaimResult
	MessageRelease
	MessageReleaseResult
	MessageTransfer
	MessageAccepted
	MessageComplete
	MessageCancel
	MessageCancelAck
	MessageDisconnect
	MessageDisconnectAck
	MessageError
)

// Frame borrows its payload from the [Decoder] that returned it. Consume it
// before
// calling Decoder.Next again.
type Frame struct {
	Type     MessageType
	Sequence uint64
	Payload  []byte
}

// Decoder retains partial header/body state across timeouts and never allocates
// after construction. Its payload is overwritten by the next complete frame.
type Decoder struct {
	maxPayload uint32
	payload    []byte
	header     [HeaderSize]byte
	headerN    int
	parsed     bool
	kind       MessageType
	sequence   uint64
	bodyLen    int
	bodyN      int
}

func NewDecoder(maxPayload uint32) *Decoder {
	return &Decoder{
		maxPayload: maxPayload,
		payload:    make([]byte, int(maxPayload)),
	}
}

// Reset discards partial frame state while preserving the decoder's fixed
// storage.
func (d *Decoder) Reset() {
	d.headerN, d.bodyN, d.bodyLen = 0, 0, 0
	d.parsed = false
}

// Next reads one complete frame. A timeout returns ErrNeedMore and preserves
// every byte already read; EOF within a frame is ErrTruncatedFrame.
func (d *Decoder) Next(r io.Reader) (Frame, error) {
	for {
		if d.headerN < HeaderSize {
			n, err := r.Read(d.header[d.headerN:])
			if n > 0 {
				d.headerN += n
			}
			if err != nil {
				return Frame{}, d.readError(err)
			}
			if n == 0 {
				return Frame{}, io.ErrNoProgress
			}
			if d.headerN < HeaderSize {
				continue
			}
		}
		if !d.parsed {
			if string(d.header[:4]) != wireMagic || d.header[7] != 0 ||
				binary.LittleEndian.Uint32(d.header[20:24]) != 0 {
				return Frame{}, ErrBadFrame
			}
			if version := binary.LittleEndian.Uint16(
				d.header[4:6],
			); version != WireVersion {
				return Frame{}, ErrBadVersion
			}
			d.kind = MessageType(d.header[6])
			if d.kind < MessageHello || d.kind > MessageError {
				return Frame{}, ErrBadFrame
			}
			d.sequence = binary.LittleEndian.Uint64(d.header[8:16])
			length := binary.LittleEndian.Uint32(d.header[16:20])
			if length > d.maxPayload {
				return Frame{}, ErrFrameTooLarge
			}
			d.bodyLen = int(length)
			d.parsed = true
			if d.bodyLen == 0 {
				return d.finish(), nil
			}
		}
		if d.bodyN < d.bodyLen {
			n, err := r.Read(d.payload[d.bodyN:d.bodyLen])
			if n > 0 {
				d.bodyN += n
			}
			if d.bodyN == d.bodyLen {
				return d.finish(), nil
			}
			if err != nil {
				return Frame{}, d.readError(err)
			}
			if n == 0 {
				return Frame{}, io.ErrNoProgress
			}
			if d.bodyN == d.bodyLen {
				return d.finish(), nil
			}
		}
	}
}

func (d *Decoder) readError(err error) error {
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		return ErrNeedMore
	}
	if err == io.EOF {
		if d.headerN != 0 || d.bodyN != 0 || d.parsed {
			return ErrTruncatedFrame
		}
		return io.EOF
	}
	return err
}

func (d *Decoder) finish() Frame {
	frame := Frame{
		Type:     d.kind,
		Sequence: d.sequence,
		Payload:  d.payload[:d.bodyLen],
	}
	d.headerN, d.bodyN, d.bodyLen = 0, 0, 0
	d.parsed = false
	return frame
}

// WriteFrame writes a complete frame without allocating. Payload bytes are
// borrowed only for the duration of the call.
func WriteFrame(
	w io.Writer,
	kind MessageType,
	sequence uint64,
	payload []byte,
) error {
	if kind < MessageHello || kind > MessageError || sequence == 0 ||
		uint64(len(payload)) > uint64(^uint32(0)) {
		return ErrBadFrame
	}
	var header [HeaderSize]byte
	copy(header[:4], wireMagic)
	binary.LittleEndian.PutUint16(header[4:6], WireVersion)
	header[6] = byte(kind)
	binary.LittleEndian.PutUint64(header[8:16], sequence)
	binary.LittleEndian.PutUint32(header[16:20], uint32(len(payload)))
	if err := writeFull(w, header[:]); err != nil {
		return err
	}
	return writeFull(w, payload)
}

func writeFull(w io.Writer, p []byte) error {
	for len(p) != 0 {
		n, err := w.Write(p)
		if n > 0 {
			p = p[n:]
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}
