package simulator

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"

	"github.com/ardnew/softusb/host"
	"github.com/ardnew/softusb/usb"
)

// Server is a single-owner event pump. One ServeConn call owns State, Runtime,
// Pool, the connection decoder and every borrowed transfer buffer until native
// result and retirement have both been observed.
type Server struct {
	config     ServerConfig
	state      host.State
	pool       usb.Pool
	runtime    host.Runtime
	attachment usb.AttachmentID

	attachmentStorage []host.AttachmentRecord
	interfaceStorage  []host.InterfaceRecord
	endpointStorage   []host.EndpointRecord
	requestSlots      []usb.RequestSlot
	completionSlots   []usb.CompletionRecord
	packetStorage     []usb.PacketResult

	claims   []claimSlot
	routes   []endpointRoute
	decoder  *Decoder
	transfer []byte
	control  []byte
	out      []byte
	packets  []usb.PacketResult
	sequence uint64
	pending  pendingTransfer
	faulted  bool
	closed   bool
}

type claimSlot struct {
	claim     host.Claim
	number    uint8
	alternate uint8
	live      bool
}

type endpointRoute struct {
	id        usb.EndpointID
	claimSlot int
	live      bool
}

type pendingTransfer struct {
	active             bool
	sequence           uint64
	token              usb.Token
	endpoint           usb.EndpointID
	length             int
	packets            int
	cancelSent         bool
	disconnecting      bool
	disconnectSequence uint64
}

// NewServer validates the descriptor image and binds fixed State/Pool storage
// before accepting traffic. The supplied driver, event source, control handler
// and claim authority remain borrowed for Server's lifetime.
func NewServer(config ServerConfig) (*Server, error) {
	if config.Limits == (Limits{}) {
		config.Limits = DefaultLimits()
	}
	if err := config.Limits.validate(); err != nil {
		return nil, err
	}
	if config.Driver == nil || config.Events == nil || config.Control == nil ||
		config.Claims == nil {
		return nil, errors.New(
			"simulator: driver, events, control and claim authority are required",
		)
	}
	if c := config.Image.Validate(); c != usb.OK {
		return nil, c
	}
	s := &Server{
		config:            config,
		attachmentStorage: make([]host.AttachmentRecord, 1),
		interfaceStorage: make(
			[]host.InterfaceRecord,
			int(config.Limits.MaxClaims),
		),
		endpointStorage: make(
			[]host.EndpointRecord,
			int(config.Limits.MaxEndpoints),
		),
		requestSlots:    make([]usb.RequestSlot, 1),
		completionSlots: make([]usb.CompletionRecord, 1),
		packetStorage: make(
			[]usb.PacketResult,
			int(config.Limits.MaxPackets),
		),
		claims: make([]claimSlot, int(config.Limits.MaxClaims)),
		routes: make(
			[]endpointRoute,
			int(config.Limits.MaxEndpoints),
		),
		decoder:  NewDecoder(config.Limits.MaxFrame),
		transfer: make([]byte, int(config.Limits.MaxPayload)),
		control:  make([]byte, int(config.Limits.MaxPayload)),
		out:      make([]byte, int(config.Limits.MaxFrame)),
		packets: make(
			[]usb.PacketResult,
			int(config.Limits.MaxPackets),
		),
	}
	if c := s.state.Init(
		s.attachmentStorage,
		s.interfaceStorage,
		s.endpointStorage,
	); c != usb.OK {
		return nil, c
	}
	var c usb.Code
	s.attachment, c = s.state.Attach(1, 1, config.Image.Speed)
	if c != usb.OK {
		return nil, c
	}
	if c := s.pool.Init(s.requestSlots, s.completionSlots, s.packetStorage,
		config.Limits.NativeUnits, config.Limits.MaxPayload); c != usb.OK {
		return nil, c
	}
	s.runtime = host.Runtime{
		State:  &s.state,
		Pool:   &s.pool,
		Driver: config.Driver,
	}
	return s, nil
}

// Attachment returns the generation-bound synthetic host attachment used by
// this simulator. Clients never choose this identity; endpoint handles are
// issued only after a successful Claim.
func (s *Server) Attachment() usb.AttachmentID { return s.attachment }

// Serve accepts and serves one TCP peer. The caller owns listener lifecycle;
// concurrent connections are intentionally not admitted because Runtime and
// Pool have one logical owner.
func (s *Server) Serve(listener net.Listener) error {
	if listener == nil {
		return errors.New("simulator: nil listener")
	}
	conn, err := listener.Accept()
	if err != nil {
		return err
	}
	return s.ServeConn(conn)
}

// ServeConn serves one peer synchronously. It returns only after any accepted
// transfer is retired and its buffer lease has been returned. If a native
// driver never produces terminal result and retirement, this call intentionally
// remains blocked rather than releasing storage still owned by native code.
func (s *Server) ServeConn(conn net.Conn) (result error) {
	if conn == nil || s.faulted {
		return usb.InvalidState
	}
	defer func() { result = errors.Join(result, conn.Close()) }()
	s.decoder.Reset()
	s.sequence = 0
	if err := s.readAndHandle(conn); err != nil {
		return err
	}
	defer func() {
		if s.pending.active || s.faulted {
			return
		}
		if cleanupErr := s.releaseAllClaims(); result == nil &&
			cleanupErr != nil {
			result = cleanupErr
		}
	}()
	for {
		frame, err := s.readFrame(conn, false)
		if err != nil {
			if err == io.EOF {
				return s.releaseAllClaims()
			}
			return err
		}
		if frame.Sequence != s.sequence+1 {
			return ErrBadFrame
		}
		s.sequence = frame.Sequence
		closed, err := s.handleFrame(conn, frame)
		if err != nil {
			return err
		}
		if closed || s.closed {
			return nil
		}
	}
}

// readAndHandle is the mandatory first HELLO exchange.
func (s *Server) readAndHandle(conn net.Conn) error {
	frame, err := s.readFrame(conn, false)
	if err != nil {
		return err
	}
	if frame.Type != MessageHello || frame.Sequence != 1 ||
		len(frame.Payload) != 0 {
		return ErrBadFrame
	}
	s.sequence = 1
	_, _, configured, c := s.state.Snapshot(s.attachment)
	if c != usb.OK {
		return c
	}
	var ack [4]byte
	ack[0], ack[1], ack[2] = byte(
		usb.OK,
	), byte(
		WireVersion,
	), byte(
		s.config.Image.Speed,
	)
	ack[3] = configured
	return WriteFrame(conn, MessageHelloAck, 1, ack[:])
}

func (s *Server) readFrame(conn net.Conn, polling bool) (Frame, error) {
	if polling {
		if err := conn.SetReadDeadline(
			time.Now().Add(s.config.Limits.PollInterval),
		); err != nil {
			return Frame{}, err
		}
	} else if err := conn.SetReadDeadline(time.Time{}); err != nil {
		return Frame{}, err
	}
	return s.decoder.Next(conn)
}

func (s *Server) handleFrame(conn net.Conn, frame Frame) (bool, error) {
	switch frame.Type {
	case MessageControl:
		return false, s.handleControl(conn, frame)
	case MessageClaim:
		return false, s.handleClaim(conn, frame)
	case MessageRelease:
		return false, s.handleRelease(conn, frame)
	case MessageTransfer:
		return false, s.handleTransfer(conn, frame)
	case MessageDisconnect:
		if len(frame.Payload) != 0 {
			return false, ErrBadFrame
		}
		if err := s.releaseAllClaims(); err != nil {
			return false, err
		}
		return true, WriteFrame(
			conn,
			MessageDisconnectAck,
			frame.Sequence,
			[]byte{byte(usb.OK)},
		)
	case MessageCancel:
		if len(frame.Payload) != 8 {
			return false, ErrBadFrame
		}
		return false, WriteFrame(
			conn,
			MessageCancelAck,
			frame.Sequence,
			[]byte{byte(usb.Stale)},
		)
	default:
		return false, ErrBadFrame
	}
}

func (s *Server) handleControl(conn net.Conn, frame Frame) error {
	p := frame.Payload
	if len(p) < controlPrefix {
		return ErrBadFrame
	}
	setup, c := usb.DecodeSetup(p[:8])
	if c != usb.OK {
		return ErrBadFrame
	}
	length := int(binary.LittleEndian.Uint32(p[8:12]))
	if length > len(s.control) || length > int(s.config.Limits.MaxPayload) {
		return ErrFrameTooLarge
	}
	in := setup.RequestType&0x80 != 0
	if in {
		if length != 0 || len(p) != controlPrefix {
			return ErrBadFrame
		}
		length = int(setup.Length)
	} else if length != int(setup.Length) || len(p) != controlPrefix+length {
		return ErrBadFrame
	}
	if length > len(s.control) {
		return ErrFrameTooLarge
	}
	if !in && length != 0 {
		copy(s.control[:length], p[controlPrefix:])
	} else if in {
		clear(s.control[:length])
	}
	if c := s.preControl(setup); c != usb.OK {
		return s.writeControlResult(conn, frame.Sequence, 0, c, 0, nil)
	}
	n, status, cause := s.config.Control.Control(setup, s.control[:length])
	if !validCode(status) || n < 0 || n > length {
		status, n = usb.AdapterFault, 0
		s.faulted = true
	}
	if status == usb.OK {
		if c := s.postControl(setup); c != usb.OK {
			status = usb.AdapterFault
			s.faulted = true
		}
	}
	responseData := []byte(nil)
	if in {
		responseData = s.control[:n]
	}
	return s.writeControlResult(
		conn,
		frame.Sequence,
		n,
		status,
		cause,
		responseData,
	)
}

func (s *Server) preControl(setup usb.Setup) usb.Code {
	if setup.RequestType == 0x00 && setup.Request == 9 && setup.Length == 0 {
		for i := range s.claims {
			if s.claims[i].live {
				return usb.Busy
			}
		}
		if setup.Value > 255 {
			return usb.Malformed
		}
		if setup.Value != 0 && !s.configurationValue(uint8(setup.Value)) {
			return usb.Unsupported
		}
	}
	return usb.OK
}

func (s *Server) postControl(setup usb.Setup) usb.Code {
	if setup.RequestType == 0x00 && setup.Request == 9 && setup.Length == 0 {
		if c := s.state.ObserveConfiguration(
			s.attachment,
			uint8(setup.Value),
		); c != usb.OK {
			return c
		}
		clear(s.claims)
		clear(s.routes)
		return usb.OK
	}
	if setup.RequestType == 0x01 && setup.Request == 11 && setup.Length == 0 {
		if setup.Value > 255 || setup.Index > 255 {
			return usb.Malformed
		}
		for i := range s.claims {
			cs := &s.claims[i]
			if !cs.live || cs.number != uint8(setup.Index) {
				continue
			}
			view, c := s.activeConfig()
			if c != usb.OK {
				return c
			}
			claim, c := s.state.ObserveAlternate(
				cs.claim,
				view,
				uint8(setup.Value),
			)
			if c != usb.OK {
				return c
			}
			cs.claim, cs.alternate = claim, uint8(setup.Value)
			return s.rebindClaim(i, view)
		}
	}
	return usb.OK
}

func (s *Server) configurationValue(value uint8) bool {
	if value == 0 {
		return true
	}
	for i := range s.config.Image.Configurations {
		view, c := s.config.Image.Configuration(uint8(i), false)
		if c == usb.OK && view.Value() == value {
			return true
		}
	}
	return false
}

func (s *Server) activeConfig() (usb.ConfigView, usb.Code) {
	_, speed, value, c := s.state.Snapshot(s.attachment)
	if c != usb.OK {
		return usb.ConfigView{}, c
	}
	if value == 0 {
		return usb.ConfigView{}, usb.InvalidState
	}
	for i := range s.config.Image.Configurations {
		view, code := s.config.Image.Configuration(uint8(i), false)
		if code == usb.OK && view.Speed() == speed && view.Value() == value {
			return view, usb.OK
		}
	}
	return usb.ConfigView{}, usb.Unsupported
}

func (s *Server) writeControlResult(
	conn net.Conn,
	seq uint64,
	count int,
	status usb.Code,
	cause int64,
	data []byte,
) error {
	p := s.out[:resultPrefix+len(data)]
	p[0] = byte(status)
	binary.LittleEndian.PutUint32(p[1:5], uint32(count))
	binary.LittleEndian.PutUint64(p[5:13], uint64(cause))
	binary.LittleEndian.PutUint16(p[13:15], 0)
	p[15] = 0
	copy(p[resultPrefix:], data)
	return WriteFrame(conn, MessageControlResult, seq, p)
}

func (s *Server) handleClaim(conn net.Conn, frame Frame) error {
	if len(frame.Payload) != 2 {
		return ErrBadFrame
	}
	number, alternate := frame.Payload[0], frame.Payload[1]
	view, c := s.activeConfig()
	if c != usb.OK {
		return s.writeClaimResult(conn, frame.Sequence, host.Claim{}, c, nil)
	}
	interfaceDesc, ok := view.Interface(number, alternate)
	if !ok {
		return s.writeClaimResult(
			conn,
			frame.Sequence,
			host.Claim{},
			usb.Unsupported,
			nil,
		)
	}
	routeFree, routeCount := s.routeCapacity()
	if routeCount+int(interfaceDesc.NumEndpoints) > len(s.routes) ||
		routeFree < 0 {
		return s.writeClaimResult(
			conn,
			frame.Sequence,
			host.Claim{},
			usb.Exhausted,
			nil,
		)
	}
	claimFree := -1
	for i := range s.claims {
		if !s.claims[i].live {
			claimFree = i
			break
		}
	}
	if claimFree < 0 {
		return s.writeClaimResult(
			conn,
			frame.Sequence,
			host.Claim{},
			usb.Exhausted,
			nil,
		)
	}
	if c := s.config.Claims.Claim(number, alternate); c != usb.OK {
		return s.writeClaimResult(conn, frame.Sequence, host.Claim{}, c, nil)
	}
	claim, c := s.state.ObserveClaim(s.attachment, view, number, alternate)
	if c != usb.OK {
		release := s.config.Claims.Release(number, alternate)
		if release != usb.OK {
			s.faulted = true
			return usb.AdapterFault
		}
		return s.writeClaimResult(conn, frame.Sequence, host.Claim{}, c, nil)
	}
	s.claims[claimFree] = claimSlot{
		claim:     claim,
		number:    number,
		alternate: alternate,
		live:      true,
	}
	start := routeFree
	for ordinal := range int(interfaceDesc.NumEndpoints) {
		endpoint, ok := view.Endpoint(number, alternate, uint8(ordinal))
		if !ok {
			return usb.AdapterFault
		}
		id, c := s.state.Bind(claim, view, endpoint.Address)
		if c != usb.OK {
			s.faulted = true
			return c
		}
		s.routes[routeFree] = endpointRoute{
			id:        id,
			claimSlot: claimFree,
			live:      true,
		}
		routeFree++
	}
	return s.writeClaimResult(
		conn,
		frame.Sequence,
		claim,
		usb.OK,
		s.routes[start:routeFree],
	)
}

func (s *Server) routeCapacity() (int, int) {
	used := 0
	for i := range s.routes {
		if s.routes[i].live {
			used++
		}
	}
	return used, used
}

func (s *Server) removeRoute(index int) {
	last := len(s.routes) - 1
	for index < last && s.routes[index+1].live {
		s.routes[index] = s.routes[index+1]
		index++
	}
	s.routes[index] = endpointRoute{}
}

func (s *Server) removeClaimRoutes(claimIndex int) {
	for n := 0; n < len(s.routes); {
		if s.routes[n].live && s.routes[n].claimSlot == claimIndex {
			s.removeRoute(n)
		} else {
			n++
		}
	}
}

func (s *Server) rebindClaim(claimIndex int, view usb.ConfigView) usb.Code {
	s.removeClaimRoutes(claimIndex)
	cs := &s.claims[claimIndex]
	interfaceDesc, ok := view.Interface(cs.number, cs.alternate)
	if !ok {
		return usb.Malformed
	}
	used := 0
	for n := range s.routes {
		if s.routes[n].live {
			used++
		}
	}
	if used+int(interfaceDesc.NumEndpoints) > len(s.routes) {
		return usb.Exhausted
	}
	for ordinal := range int(interfaceDesc.NumEndpoints) {
		ep, ok := view.Endpoint(cs.number, cs.alternate, uint8(ordinal))
		if !ok {
			return usb.Malformed
		}
		id, c := s.state.Bind(cs.claim, view, ep.Address)
		if c != usb.OK {
			return c
		}
		s.routes[used] = endpointRoute{
			id:        id,
			claimSlot: claimIndex,
			live:      true,
		}
		used++
	}
	return usb.OK
}

func (s *Server) writeClaimResult(
	conn net.Conn,
	seq uint64,
	claim host.Claim,
	status usb.Code,
	routes []endpointRoute,
) error {
	length := 1 + claimWireSize + 1 + len(routes)*endpointWireSize
	if length > len(s.out) {
		return ErrFrameTooLarge
	}
	p := s.out[:length]
	p[0] = byte(status)
	if status == usb.OK {
		marshalClaim(p[1:1+claimWireSize], fromHostClaim(claim))
	} else {
		clear(p[1 : 1+claimWireSize])
	}
	p[1+claimWireSize] = byte(len(routes))
	offset := 2 + claimWireSize
	for i := range routes {
		marshalEndpoint(p[offset:offset+endpointWireSize], routes[i].id)
		offset += endpointWireSize
	}
	return WriteFrame(conn, MessageClaimResult, seq, p)
}

func (s *Server) handleRelease(conn net.Conn, frame Frame) error {
	if len(frame.Payload) != claimWireSize {
		return ErrBadFrame
	}
	claim, ok := unmarshalClaim(frame.Payload)
	if !ok {
		return ErrBadFrame
	}
	status := s.releaseClaim(claim)
	return WriteFrame(
		conn,
		MessageReleaseResult,
		frame.Sequence,
		[]byte{byte(status)},
	)
}

func (s *Server) releaseClaim(handle ClaimHandle) usb.Code {
	for i := range s.claims {
		cs := &s.claims[i]
		if !cs.live || fromHostClaim(cs.claim) != handle {
			continue
		}
		if c := s.config.Claims.Release(cs.number, cs.alternate); c != usb.OK {
			return c
		}
		if c := s.state.ReleaseClaim(cs.claim); c != usb.OK {
			s.faulted = true
			return usb.AdapterFault
		}
		s.removeClaimRoutes(i)
		*cs = claimSlot{}
		return usb.OK
	}
	return usb.Stale
}

func (s *Server) releaseAllClaims() error {
	for i := range s.claims {
		cs := &s.claims[i]
		if !cs.live {
			continue
		}
		if c := s.config.Claims.Release(cs.number, cs.alternate); c != usb.OK {
			s.faulted = true
			return c
		}
		if c := s.state.ReleaseClaim(cs.claim); c != usb.OK {
			s.faulted = true
			return usb.AdapterFault
		}
		s.removeClaimRoutes(i)
		*cs = claimSlot{}
	}
	return nil
}

func (s *Server) handleTransfer(conn net.Conn, frame Frame) error {
	p := frame.Payload
	if len(p) < endpointWireSize+6 {
		return ErrBadFrame
	}
	id, ok := unmarshalEndpoint(p[:endpointWireSize])
	if !ok {
		return ErrBadFrame
	}
	packetCount := int(
		binary.LittleEndian.Uint16(p[endpointWireSize : endpointWireSize+2]),
	)
	length := int(
		binary.LittleEndian.Uint32(p[endpointWireSize+2 : endpointWireSize+6]),
	)
	if length > len(s.transfer) || len(p) != endpointWireSize+6+length ||
		packetCount > int(s.config.Limits.MaxPackets) {
		return ErrFrameTooLarge
	}
	descriptor, c := s.state.EndpointDescriptor(id)
	if c != usb.OK || !s.routed(id) {
		return s.writeAccepted(conn, frame.Sequence, usb.Stale)
	}
	if (descriptor.TransferType() == usb.Isochronous) != (packetCount > 0) ||
		(descriptor.TransferType() != usb.Isochronous && packetCount != 0) ||
		(descriptor.TransferType() == usb.Isochronous && length != packetCount*int(descriptor.MaxPacketSize)) {
		return s.writeAccepted(conn, frame.Sequence, usb.Malformed)
	}
	if descriptor.Address.Direction() == usb.In {
		clear(s.transfer[:length])
	} else {
		copy(s.transfer[:length], p[endpointWireSize+6:])
	}
	token, c := s.runtime.Submit(id, s.transfer[:length], packetCount)
	if c != usb.OK {
		if token.Generation != 0 {
			s.faulted = true
		}
		return s.writeAccepted(conn, frame.Sequence, c)
	}
	s.pending = pendingTransfer{
		active:   true,
		sequence: frame.Sequence,
		token:    token,
		endpoint: id,
		length:   length,
		packets:  packetCount,
	}
	if err := s.writeAccepted(conn, frame.Sequence, usb.OK); err != nil {
		return s.drainPending(err)
	}
	return s.waitPending(conn)
}

func (s *Server) routed(id usb.EndpointID) bool {
	for i := range s.routes {
		if s.routes[i].live && s.routes[i].id == id {
			return true
		}
	}
	return false
}

func (s *Server) writeAccepted(
	conn net.Conn,
	seq uint64,
	status usb.Code,
) error {
	return WriteFrame(conn, MessageAccepted, seq, []byte{byte(status)})
}

func (s *Server) waitPending(conn net.Conn) error {
	for s.pending.active {
		s.pumpEvent()
		if _, c := s.pool.Peek(s.pending.token); c == usb.OK {
			return s.finishPending(conn)
		} else if c != usb.Busy && c != usb.InvalidState {
			s.faulted = true
			return s.drainPending(c)
		}
		frame, err := s.readFrame(conn, true)
		if err == nil {
			if frame.Sequence != s.sequence+1 {
				s.faulted = true
				return s.drainPending(ErrBadFrame)
			}
			s.sequence = frame.Sequence
			switch frame.Type {
			case MessageCancel:
				if len(frame.Payload) != 8 ||
					binary.LittleEndian.Uint64(
						frame.Payload,
					) != s.pending.sequence {
					return s.drainPending(ErrBadFrame)
				}
				status := usb.Busy
				if !s.pending.cancelSent {
					s.pending.cancelSent = true
					status = s.runtime.Cancel(s.pending.token)
				}
				if e := WriteFrame(
					conn,
					MessageCancelAck,
					frame.Sequence,
					[]byte{byte(status)},
				); e != nil {
					return s.drainPending(e)
				}
			case MessageDisconnect:
				if len(frame.Payload) != 0 {
					return s.drainPending(ErrBadFrame)
				}
				s.pending.disconnecting = true
				s.pending.disconnectSequence = frame.Sequence
				if !s.pending.cancelSent {
					s.pending.cancelSent = true
					_ = s.runtime.Cancel(s.pending.token)
				}
			default:
				if e := WriteFrame(
					conn,
					MessageError,
					frame.Sequence,
					[]byte{byte(usb.Busy)},
				); e != nil {
					return s.drainPending(e)
				}
			}
			continue
		}
		if err == io.EOF {
			return s.drainPending(nil)
		}
		if err != ErrNeedMore {
			return s.drainPending(err)
		}
	}
	return nil
}

func (s *Server) pumpEvent() {
	event, ok := s.config.Events.NextEvent()
	if !ok {
		return
	}
	var c usb.Code
	switch event.Kind {
	case EventResult:
		c = s.pool.Record(event.Token, event.Result)
	case EventRetired:
		c = s.pool.Retire(event.Token)
	default:
		c = usb.AdapterFault
	}
	if c != usb.OK {
		s.faulted = true
	}
}

func (s *Server) finishPending(conn net.Conn) error {
	pending := s.pending
	completion, c := s.pool.Take(pending.token, s.packets[:pending.packets])
	if c != usb.OK {
		s.faulted = true
		return c
	}
	if pending.disconnecting {
		if err := s.releaseAllClaims(); err != nil {
			return err
		}
		if err := WriteFrame(
			conn,
			MessageDisconnectAck,
			pending.disconnectSequence,
			[]byte{byte(usb.OK)},
		); err != nil {
			return err
		}
		s.closed = true
		return nil
	}
	result := completion.Result
	dataLen := 0
	if pending.endpoint.Address.Direction() == usb.In {
		if pending.packets == 0 {
			dataLen = result.Bytes
		} else {
			slotSize := pending.length / pending.packets
			for i := range result.Packets {
				packetLen := result.Packets[i].Bytes
				if packetLen > slotSize {
					packetLen = slotSize
				}
				dataLen += packetLen
			}
		}
	}
	length := resultPrefix + len(result.Packets)*packetWireSize + dataLen
	if length > len(s.out) {
		return ErrFrameTooLarge
	}
	p := s.out[:length]
	p[0] = byte(result.Status)
	binary.LittleEndian.PutUint32(p[1:5], uint32(result.Bytes))
	binary.LittleEndian.PutUint64(p[5:13], uint64(result.Cause))
	if completion.StopRequested {
		p[13] = 1
	} else {
		p[13] = 0
	}
	binary.LittleEndian.PutUint16(p[14:16], uint16(len(result.Packets)))
	offset := resultPrefix
	for i := range result.Packets {
		packet := result.Packets[i]
		binary.LittleEndian.PutUint32(p[offset:offset+4], uint32(packet.Bytes))
		p[offset+4] = byte(packet.Status)
		binary.LittleEndian.PutUint64(
			p[offset+5:offset+13],
			uint64(packet.Cause),
		)
		offset += packetWireSize
	}
	if dataLen != 0 {
		if pending.packets == 0 {
			copy(p[offset:], completion.Buffer[:dataLen])
		} else {
			slotSize := pending.length / pending.packets
			for i := range result.Packets {
				packetLen := result.Packets[i].Bytes
				if packetLen > slotSize {
					packetLen = slotSize
				}
				copy(p[offset:offset+packetLen],
					completion.Buffer[i*slotSize:i*slotSize+packetLen])
				offset += packetLen
			}
		}
	}
	return WriteFrame(conn, MessageComplete, pending.sequence, p)
}

func (s *Server) drainPending(cause error) error {
	if !s.pending.active {
		return cause
	}
	if !s.pending.cancelSent {
		s.pending.cancelSent = true
		_ = s.runtime.Cancel(s.pending.token)
	}
	for s.pending.active {
		if _, c := s.pool.Peek(s.pending.token); c == usb.OK {
			if take := s.pool.Release(s.pending.token); take != usb.OK {
				s.faulted = true
				return take
			}
			s.pending = pendingTransfer{}
			break
		} else if c != usb.Busy && c != usb.InvalidState {
			s.faulted = true
			return c
		}
		s.pumpEvent()
		time.Sleep(s.config.Limits.PollInterval)
	}
	return cause
}
