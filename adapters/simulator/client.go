package simulator

import (
	"encoding/binary"
	"errors"
	"net"

	"github.com/ardnew/softusb/usb"
)

var ErrClientState = errors.New("simulator: invalid client state")

// ClientResult is one forwarded endpoint-zero result.
type ClientResult struct {
	Bytes  int
	Status usb.Code
	Cause  int64
}

// Client is a single-owner request/response peer. It allocates all codec and
// wire scratch at construction; caller buffers remain borrowed through
// WaitTransfer.
type Client struct {
	conn      net.Conn
	limits    Limits
	decoder   *Decoder
	out       []byte
	endpoints []usb.EndpointID
	packets   []usb.PacketResult
	sequence  uint64
	ready     bool
	closed    bool

	pending         bool
	pendingSequence uint64
	pendingEndpoint usb.EndpointID
	pendingBuffer   []byte
	pendingPackets  int
	pendingResult   TransferResult
	pendingComplete bool
}

// NewClient initializes fixed scratch storage for one TCP connection.
func NewClient(conn net.Conn, limits Limits) (*Client, error) {
	if conn == nil {
		return nil, errors.New("simulator: nil connection")
	}
	if limits == (Limits{}) {
		limits = DefaultLimits()
	}
	if err := limits.validate(); err != nil {
		return nil, err
	}
	return &Client{
		conn: conn, limits: limits, decoder: NewDecoder(limits.MaxFrame),
		out:       make([]byte, int(limits.MaxFrame)),
		endpoints: make([]usb.EndpointID, int(limits.MaxEndpoints)),
		packets:   make([]usb.PacketResult, int(limits.MaxPackets)),
	}, nil
}

// Handshake negotiates the one supported wire version and observes the remote
// attachment's speed/configuration state.
func (c *Client) Handshake() (speed usb.Speed, configuration uint8, err error) {
	if c.closed || c.ready || c.sequence != 0 {
		return 0, 0, ErrClientState
	}
	if err = WriteFrame(c.conn, MessageHello, 1, nil); err != nil {
		return 0, 0, err
	}
	frame, err := c.decoder.Next(c.conn)
	if err != nil {
		return 0, 0, err
	}
	if frame.Type != MessageHelloAck || frame.Sequence != 1 ||
		len(frame.Payload) != 4 ||
		frame.Payload[1] != byte(WireVersion) {
		return 0, 0, ErrBadFrame
	}
	status := usb.Code(frame.Payload[0])
	if !validCode(status) || status != usb.OK {
		return 0, 0, status
	}
	speed, configuration = usb.Speed(frame.Payload[2]), frame.Payload[3]
	if speed < usb.Low || speed > usb.High {
		return 0, 0, ErrBadFrame
	}
	c.sequence, c.ready = 1, true
	return speed, configuration, nil
}

// Control forwards one complete endpoint-zero SETUP/data transaction. For IN,
// data is the caller-owned destination of exactly SETUP.Length bytes; for OUT
// it is the exact SETUP.Length payload. Partial bytes and terminal status are
// kept.
func (c *Client) Control(setup usb.Setup, data []byte) (ClientResult, error) {
	if err := c.usable(); err != nil || c.pending {
		if err != nil {
			return ClientResult{}, err
		}
		return ClientResult{}, ErrClientState
	}
	if len(data) != int(setup.Length) || len(data) > int(c.limits.MaxPayload) {
		return ClientResult{}, usb.ShortBuffer
	}
	in := setup.RequestType&0x80 != 0
	length := 0
	if !in {
		length = len(data)
	}
	p := c.out[:controlPrefix+length]
	if code := setup.MarshalTo(p[:8]); code != usb.OK {
		return ClientResult{}, code
	}
	binary.LittleEndian.PutUint32(p[8:12], uint32(length))
	if !in {
		copy(p[controlPrefix:], data)
	}
	seq := c.nextSequence()
	if err := WriteFrame(c.conn, MessageControl, seq, p); err != nil {
		return ClientResult{}, err
	}
	frame, err := c.response(MessageControlResult, seq)
	if err != nil {
		return ClientResult{}, err
	}
	if len(frame.Payload) < resultPrefix || frame.Payload[13] != 0 ||
		frame.Payload[14] != 0 ||
		frame.Payload[15] != 0 {
		return ClientResult{}, ErrBadFrame
	}
	status := usb.Code(frame.Payload[0])
	count := int(binary.LittleEndian.Uint32(frame.Payload[1:5]))
	if !validCode(status) || count > len(data) {
		return ClientResult{}, ErrBadFrame
	}
	dataLen := 0
	if in {
		dataLen = count
	}
	if len(frame.Payload) != resultPrefix+dataLen {
		return ClientResult{}, ErrBadFrame
	}
	if in {
		copy(data[:count], frame.Payload[resultPrefix:])
	}
	return ClientResult{
		Bytes:  count,
		Status: status,
		Cause:  int64(binary.LittleEndian.Uint64(frame.Payload[5:13])),
	}, nil
}

// Claim explicitly acquires an interface and returns its generation-bound
// endpoint handles. Endpoints borrows client storage until the next Claim.
func (c *Client) Claim(number, alternate uint8) (ClaimSet, usb.Code, error) {
	if err := c.usable(); err != nil || c.pending {
		if err != nil {
			return ClaimSet{}, 0, err
		}
		return ClaimSet{}, 0, ErrClientState
	}
	seq := c.nextSequence()
	if err := WriteFrame(
		c.conn,
		MessageClaim,
		seq,
		[]byte{number, alternate},
	); err != nil {
		return ClaimSet{}, 0, err
	}
	frame, err := c.response(MessageClaimResult, seq)
	if err != nil {
		return ClaimSet{}, 0, err
	}
	if len(frame.Payload) < 2+claimWireSize {
		return ClaimSet{}, 0, ErrBadFrame
	}
	status := usb.Code(frame.Payload[0])
	if !validCode(status) {
		return ClaimSet{}, 0, ErrBadFrame
	}
	count := int(frame.Payload[1+claimWireSize])
	if count > len(c.endpoints) ||
		len(frame.Payload) != 2+claimWireSize+count*endpointWireSize {
		return ClaimSet{}, 0, ErrBadFrame
	}
	if status != usb.OK {
		if count != 0 {
			return ClaimSet{}, 0, ErrBadFrame
		}
		return ClaimSet{}, status, nil
	}
	handle, ok := unmarshalClaim(frame.Payload[1 : 1+claimWireSize])
	if !ok {
		return ClaimSet{}, 0, ErrBadFrame
	}
	offset := 2 + claimWireSize
	for i := range count {
		id, valid := unmarshalEndpoint(
			frame.Payload[offset : offset+endpointWireSize],
		)
		if !valid {
			return ClaimSet{}, 0, ErrBadFrame
		}
		c.endpoints[i] = id
		offset += endpointWireSize
	}
	return ClaimSet{Handle: handle, Endpoints: c.endpoints[:count]}, usb.OK, nil
}

// Release releases a previously issued claim. A stale/double release is
// returned as the core [usb.Code] without changing client state.
func (c *Client) Release(handle ClaimHandle) (usb.Code, error) {
	if err := c.usable(); err != nil || c.pending {
		if err != nil {
			return 0, err
		}
		return 0, ErrClientState
	}
	p := c.out[:claimWireSize]
	marshalClaim(p, handle)
	seq := c.nextSequence()
	if err := WriteFrame(c.conn, MessageRelease, seq, p); err != nil {
		return 0, err
	}
	frame, err := c.response(MessageReleaseResult, seq)
	if err != nil {
		return 0, err
	}
	if len(frame.Payload) != 1 || !validCode(usb.Code(frame.Payload[0])) {
		return 0, ErrBadFrame
	}
	return usb.Code(frame.Payload[0]), nil
}

// SubmitTransfer sends a bulk, interrupt, or isochronous request and returns
// the
// native acceptance decision independently of terminal completion. For IN,
// buffer length is the requested size; for OUT it is the payload. ISO packet
// geometry is interpreted against the claimed endpoint descriptor by the
// server.
func (c *Client) SubmitTransfer(
	endpoint usb.EndpointID,
	buffer []byte,
	packetCount uint16,
) (Submission, error) {
	if err := c.usable(); err != nil || c.pending {
		if err != nil {
			return Submission{}, err
		}
		return Submission{}, ErrClientState
	}
	if !endpoint.Valid() || len(buffer) > int(c.limits.MaxPayload) ||
		packetCount > c.limits.MaxPackets {
		return Submission{}, usb.Malformed
	}
	payloadLength := endpointWireSize + 6 + len(buffer)
	if payloadLength > int(c.limits.MaxFrame) {
		return Submission{}, ErrFrameTooLarge
	}
	p := c.out[:payloadLength]
	marshalEndpoint(p[:endpointWireSize], endpoint)
	binary.LittleEndian.PutUint16(
		p[endpointWireSize:endpointWireSize+2],
		packetCount,
	)
	binary.LittleEndian.PutUint32(
		p[endpointWireSize+2:endpointWireSize+6],
		uint32(len(buffer)),
	)
	if endpoint.Address.Direction() == usb.In {
		clear(p[endpointWireSize+6:])
	} else {
		copy(p[endpointWireSize+6:], buffer)
	}
	seq := c.nextSequence()
	if err := WriteFrame(c.conn, MessageTransfer, seq, p); err != nil {
		return Submission{}, err
	}
	frame, err := c.response(MessageAccepted, seq)
	if err != nil {
		return Submission{}, err
	}
	if len(frame.Payload) != 1 || !validCode(usb.Code(frame.Payload[0])) {
		return Submission{}, ErrBadFrame
	}
	status := usb.Code(frame.Payload[0])
	submission := Submission{
		Sequence: seq,
		Accepted: status == usb.OK,
		Status:   status,
	}
	if submission.Accepted {
		c.pending, c.pendingSequence, c.pendingEndpoint = true, seq, endpoint
		c.pendingBuffer, c.pendingPackets = buffer, int(packetCount)
		c.pendingComplete = false
	}
	return submission, nil
}

// CancelTransfer requests cancellation but does not treat the acknowledgement
// as terminal completion or release. WaitTransfer remains required.
func (c *Client) CancelTransfer(sequence uint64) (usb.Code, error) {
	if err := c.usable(); err != nil {
		return 0, err
	}
	if !c.pending || sequence != c.pendingSequence {
		return usb.Stale, nil
	}
	p := c.out[:8]
	binary.LittleEndian.PutUint64(p, sequence)
	cancelSeq := c.nextSequence()
	if err := WriteFrame(c.conn, MessageCancel, cancelSeq, p); err != nil {
		return 0, err
	}
	for {
		frame, err := c.decoder.Next(c.conn)
		if err != nil {
			return 0, err
		}
		if frame.Type == MessageComplete && frame.Sequence == sequence {
			if err := c.cacheCompletion(frame); err != nil {
				return 0, err
			}
			continue
		}
		if frame.Type != MessageCancelAck || frame.Sequence != cancelSeq ||
			len(frame.Payload) != 1 ||
			!validCode(usb.Code(frame.Payload[0])) {
			return 0, ErrBadFrame
		}
		return usb.Code(frame.Payload[0]), nil
	}
}

// WaitTransfer waits for both the terminal result and retirement, then copies
// packet outcomes into dst. A short dst leaves the accepted request pending.
func (c *Client) WaitTransfer(
	sequence uint64,
	dst []usb.PacketResult,
) (TransferResult, error) {
	if err := c.usable(); err != nil {
		return TransferResult{}, err
	}
	if !c.pending || sequence != c.pendingSequence {
		return TransferResult{}, ErrClientState
	}
	if !c.pendingComplete {
		frame, err := c.response(MessageComplete, sequence)
		if err != nil {
			return TransferResult{}, err
		}
		if err := c.cacheCompletion(frame); err != nil {
			return TransferResult{}, err
		}
	}
	if len(dst) < len(c.packets[:c.pendingPackets]) && c.pendingPackets != 0 {
		return TransferResult{}, usb.ShortBuffer
	}
	packets := dst[:c.pendingPackets]
	copy(packets, c.packets[:c.pendingPackets])
	result := c.pendingResult
	result.Packets = packets
	c.pending, c.pendingComplete = false, false
	c.pendingBuffer = nil
	return result, nil
}

func (c *Client) cacheCompletion(frame Frame) error {
	p := frame.Payload
	if frame.Type != MessageComplete || frame.Sequence != c.pendingSequence ||
		len(p) < resultPrefix {
		return ErrBadFrame
	}
	status := usb.Code(p[0])
	bytes := int(binary.LittleEndian.Uint32(p[1:5]))
	if !validCode(status) || bytes > len(c.pendingBuffer) || p[13] > 1 {
		return ErrBadFrame
	}
	count := int(binary.LittleEndian.Uint16(p[14:16]))
	if count != c.pendingPackets || count > len(c.packets) {
		return ErrBadFrame
	}
	offset := resultPrefix
	packetBytes := 0
	for i := range count {
		if len(p) < offset+packetWireSize {
			return ErrBadFrame
		}
		packetLen := int(binary.LittleEndian.Uint32(p[offset : offset+4]))
		packetStatus := usb.Code(p[offset+4])
		if packetLen > len(c.pendingBuffer) || !validCode(packetStatus) ||
			packetBytes > len(c.pendingBuffer)-packetLen {
			return ErrBadFrame
		}
		c.packets[i] = usb.PacketResult{
			Bytes:  packetLen,
			Status: packetStatus,
			Cause:  int64(binary.LittleEndian.Uint64(p[offset+5 : offset+13])),
		}
		packetBytes += packetLen
		offset += packetWireSize
	}
	dataLen := 0
	if c.pendingEndpoint.Address.Direction() == usb.In {
		if count == 0 {
			dataLen = bytes
		} else {
			slotSize := len(c.pendingBuffer) / count
			for i := range count {
				packetLen := c.packets[i].Bytes
				if packetLen > slotSize {
					packetLen = slotSize
				}
				dataLen += packetLen
			}
		}
	}
	if len(p) != offset+dataLen || (count != 0 && packetBytes != bytes) {
		return ErrBadFrame
	}
	if dataLen != 0 {
		if count == 0 {
			copy(c.pendingBuffer[:dataLen], p[offset:])
		} else {
			slotSize := len(c.pendingBuffer) / count
			dataOffset := offset
			for i := range count {
				packetLen := c.packets[i].Bytes
				if packetLen > slotSize {
					packetLen = slotSize
				}
				slotOffset := i * slotSize
				copy(c.pendingBuffer[slotOffset:slotOffset+packetLen],
					p[dataOffset:dataOffset+packetLen])
				dataOffset += packetLen
			}
		}
	}
	c.pendingResult = TransferResult{
		Bytes:         bytes,
		Status:        status,
		Cause:         int64(binary.LittleEndian.Uint64(p[5:13])),
		StopRequested: p[13] != 0,
	}
	c.pendingComplete = true
	return nil
}

// Close sends DISCONNECT and waits until the server has drained any accepted
// transfer. The server must not acknowledge early while native storage is live.
func (c *Client) Close() error {
	if c.closed {
		return nil
	}
	if !c.ready {
		c.closed = true
		return c.conn.Close()
	}
	seq := c.nextSequence()
	if err := WriteFrame(c.conn, MessageDisconnect, seq, nil); err != nil {
		c.closed = true
		_ = c.conn.Close()
		return err
	}
	for {
		frame, err := c.decoder.Next(c.conn)
		if err != nil {
			c.closed = true
			_ = c.conn.Close()
			return err
		}
		if frame.Type == MessageComplete && c.pending &&
			frame.Sequence == c.pendingSequence {
			if err := c.cacheCompletion(frame); err != nil {
				return err
			}
			continue
		}
		if frame.Type == MessageDisconnectAck && frame.Sequence == seq &&
			len(frame.Payload) == 1 &&
			usb.Code(frame.Payload[0]) == usb.OK {
			c.pending, c.closed = false, true
			return c.conn.Close()
		}
	}
}

func (c *Client) usable() error {
	if c.closed || !c.ready {
		return ErrClientState
	}
	return nil
}

func (c *Client) nextSequence() uint64 {
	c.sequence++
	return c.sequence
}

func (c *Client) response(kind MessageType, sequence uint64) (Frame, error) {
	frame, err := c.decoder.Next(c.conn)
	if err != nil {
		return Frame{}, err
	}
	if frame.Type == MessageError && frame.Sequence == sequence &&
		len(frame.Payload) == 1 &&
		validCode(usb.Code(frame.Payload[0])) {
		return Frame{}, usb.Code(frame.Payload[0])
	}
	if frame.Type != kind || frame.Sequence != sequence {
		return Frame{}, ErrBadFrame
	}
	return frame, nil
}
