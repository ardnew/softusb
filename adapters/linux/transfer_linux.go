//go:build linux && (amd64 || arm64)

package linux

import (
	"errors"
	"syscall"
	"time"
	"unsafe"

	"github.com/ardnew/softusb/usb"
)

var _ interface {
	NativeUnits(usb.EndpointID, int, int) (uint32, usb.Code)
	Submit(usb.Token, usb.EndpointID, []byte, int) usb.Code
	Cancel(usb.Token) usb.Code
} = (*Session)(nil)

func nativeCode(status int32) usb.Code {
	if status == 0 {
		return usb.OK
	}
	switch syscall.Errno(-int64(status)) {
	case syscall.ENOENT, syscall.ECONNRESET, syscall.ECANCELED:
		return usb.Cancelled
	case syscall.ENODEV, syscall.ESHUTDOWN:
		return usb.Disconnected
	case syscall.EPIPE:
		return usb.Stall
	case syscall.ETIMEDOUT:
		return usb.TimedOut
	case syscall.ENOMEM, syscall.ENOSPC:
		return usb.Exhausted
	case syscall.EBUSY:
		return usb.Busy
	default:
		return usb.IOFailure
	}
}

func (s *Session) endpoint(id usb.EndpointID) (*endpoint, usb.Code) {
	if !id.Valid() || id.Address.Number() == 0 {
		return nil, usb.Stale
	}
	if id.Attachment != s.attachment {
		return nil, usb.Stale
	}
	ep := &s.endpoints[endpointIndex(id.Address)]
	if ep.id != id {
		return nil, usb.Stale
	}
	if c := s.host.state.ValidateEndpoint(id); c != usb.OK {
		return nil, c
	}
	return ep, usb.OK
}

// NativeUnits reserves one preallocated native record through consumer
// handback.
func (s *Session) NativeUnits(
	id usb.EndpointID,
	bytes, packets int,
) (uint32, usb.Code) {
	s.last = 0
	if err := s.usable(); err != nil {
		return 0, err.(usb.Code)
	}
	ep, c := s.endpoint(id)
	if c != usb.OK {
		return 0, c
	}
	if bytes < 0 || packets < 0 {
		return 0, usb.Malformed
	}
	if bytes > s.limits.TransferBytes || packets > s.limits.IsoPackets {
		return 0, usb.Exhausted
	}
	if ep.descriptor.TransferType() == usb.Isochronous {
		if packets == 0 || len(s.isoLengths) != packets {
			return 0, usb.Unsupported
		}
	} else if packets != 0 {
		return 0, usb.Malformed
	}
	return 1, usb.OK
}

func (s *Session) urb(slot int) *nativeURB {
	return (*nativeURB)(unsafe.Pointer(&s.arena[slot*s.stride]))
}

func (s *Session) frames(slot, count int) []nativePacket {
	if count == 0 {
		return nil
	}
	return unsafe.Slice(
		(*nativePacket)(unsafe.Pointer(&s.arena[slot*s.stride+urbSize])),
		count,
	)
}

func (s *Session) payload(slot int) []byte {
	start := slot*s.stride + s.payloadOffset
	return s.arena[start : start+8+s.limits.TransferBytes]
}

// Submit is the host.Driver boundary. Call through Runtime.Submit instead.
func (s *Session) Submit(
	token usb.Token,
	id usb.EndpointID,
	buffer []byte,
	packets int,
) usb.Code {
	if _, c := s.NativeUnits(id, len(buffer), packets); c != usb.OK {
		return c
	}
	ep, c := s.endpoint(id)
	if c != usb.OK {
		return c
	}
	return s.submit(token, id, buffer, packets, ep, nil)
}

func (s *Session) submit(
	token usb.Token,
	id usb.EndpointID,
	buffer []byte,
	packets int,
	ep *endpoint,
	setup *usb.Setup,
) usb.Code {
	if int(token.Slot) >= len(s.requests) {
		return usb.Exhausted
	}
	slot := int(token.Slot)
	r := &s.requests[slot]
	if r.pending {
		return usb.Busy
	}
	u := s.urb(slot)
	*u = nativeURB{}
	data := s.payload(slot)
	offset := 0
	direction := id.Address.Direction()
	number := int16(-1)
	if setup != nil {
		offset = 8
		u.Kind = 2
		u.Endpoint = 0
		if code := setup.MarshalTo(data[:8]); code != usb.OK {
			return code
		}
		direction = usb.Direction(setup.RequestType & 0x80)
		if setup.RequestType&31 == 1 {
			number = int16(uint8(setup.Index))
		}
	} else {
		number = int16(ep.number)
		u.Endpoint = uint8(id.Address)
		switch ep.descriptor.TransferType() {
		case usb.Bulk:
			u.Kind = 3
		case usb.Interrupt:
			u.Kind = 1
		case usb.Isochronous:
			u.Kind = 0
		default:
			return usb.Unsupported
		}
	}
	if direction == usb.Out {
		copy(data[offset:], buffer)
	}
	u.Buffer = uintptr(unsafe.Pointer(&data[0]))
	u.Length = int32(len(buffer) + offset)
	if packets > 0 {
		u.Flags = 2 // USBDEVFS_URB_ISO_ASAP: the native host owns scheduling.
		u.Packets = int32(packets)
		frames := s.frames(slot, packets)
		for i, length := range s.isoLengths {
			frames[i] = nativePacket{Length: length}
		}
	}
	*r = nativeRequest{
		token:     token,
		buffer:    buffer,
		endpoint:  id,
		control:   setup != nil,
		direction: direction,
		number:    number,
		offset:    offset,
		packets:   packets,
	}
	if _, e := s.ioctl(s.fd, ioctlSubmit, unsafe.Pointer(u)); e != 0 {
		s.last = e
		*r = nativeRequest{}
		return nativeCode(-int32(e))
	}
	r.pending = true
	s.pending++
	return usb.OK
}

// SubmitIso uses requested lengths as buffer offsets, including short/error
// packets.
// Each length is bounded by the endpoint's bytes per service opportunity.
// Payload bytes equal the sum of lengths. No frame layout is inferred from a
// count.
func (s *Session) SubmitIso(
	id usb.EndpointID,
	buffer []byte,
	lengths []uint32,
) (usb.Token, usb.Code) {
	if err := s.usable(); err != nil {
		return usb.Token{}, err.(usb.Code)
	}
	ep, c := s.endpoint(id)
	if c != usb.OK {
		return usb.Token{}, c
	}
	if ep.descriptor.TransferType() != usb.Isochronous || len(lengths) == 0 {
		return usb.Token{}, usb.Malformed
	}
	if len(lengths) > s.limits.IsoPackets {
		return usb.Token{}, usb.Exhausted
	}
	max := uint32(
		ep.descriptor.MaxPacketSize&0x7ff,
	) * (1 + uint32((ep.descriptor.MaxPacketSize>>11)&3))
	sum := uint64(0)
	for _, n := range lengths {
		if n > max {
			return usb.Token{}, usb.Malformed
		}
		sum += uint64(n)
	}
	if sum != uint64(len(buffer)) {
		return usb.Token{}, usb.Malformed
	}
	s.isoLengths = lengths
	token, c := s.Runtime.Submit(id, buffer, len(lengths))
	s.isoLengths = nil
	return token, c
}

// SubmitControl reserves the data lease separately from the native SETUP
// prefix.
// Standard state changes must use typed methods. Interface/endpoint recipients
// require explicit local authority even when the kernel would auto-claim them.
func (s *Session) SubmitControl(
	setup usb.Setup,
	buffer []byte,
) (usb.Token, usb.Code) {
	if err := s.usable(); err != nil {
		return usb.Token{}, err.(usb.Code)
	}
	s.last = 0
	if int(setup.Length) != len(buffer) {
		return usb.Token{}, usb.Malformed
	}
	if len(buffer) > s.limits.TransferBytes {
		return usb.Token{}, usb.Exhausted
	}
	if setup.RequestType&0x60 == 0x60 || setup.RequestType&31 > 2 {
		return usb.Token{}, usb.Unsupported
	}
	if setup.RequestType&0x60 == 0 {
		if setup.RequestType&0x80 == 0 ||
			(setup.Request != 0 && setup.Request != 6 && setup.Request != 8 && setup.Request != 10 && setup.Request != 12) {
			return usb.Token{}, usb.Unsupported
		}
	}
	recipient := setup.RequestType & 31
	switch recipient {
	case 1:
		nr := uint8(setup.Index)
		if nr >= 64 || !s.claims[nr].used {
			return usb.Token{}, usb.InvalidState
		}
	case 2:
		address := usb.EndpointAddress(uint8(setup.Index))
		if !address.Valid() {
			return usb.Token{}, usb.Malformed
		}
		if address.Number() != 0 &&
			!s.endpoints[endpointIndex(address)].id.Valid() {
			return usb.Token{}, usb.InvalidState
		}
	}
	address := usb.EndpointAddress(setup.RequestType & 0x80)
	id := usb.EndpointID{
		Attachment: s.attachment,
		Epoch:      s.attachment.Generation,
		Address:    address,
	}
	token, c := s.pool.Begin(id, buffer, 0, 1)
	if c != usb.OK {
		return usb.Token{}, c
	}
	native := s.submit(token, id, buffer, 0, nil, &setup)
	c = s.pool.ResolveSubmit(token, native == usb.OK)
	if c != usb.OK {
		return token, c
	}
	if native != usb.OK {
		return usb.Token{}, native
	}
	return token, usb.OK
}

// Cancel requests stopping one URB. It never publishes or retires a result.
// This adapter never uses BULK_CONTINUATION, which can widen kernel
// cancellation.
// Call Runtime.Cancel for endpoints or CancelRequest for either transfer kind.
func (s *Session) Cancel(token usb.Token) usb.Code {
	if s.closed {
		return usb.InvalidState
	}
	if int(token.Slot) >= len(s.requests) {
		return usb.Stale
	}
	r := &s.requests[token.Slot]
	if !r.pending || r.token != token {
		return usb.Stale
	}
	_, e := s.ioctl(s.fd, ioctlDiscard, unsafe.Pointer(s.urb(int(token.Slot))))
	s.last = e
	if e == 0 || e == syscall.EINVAL || e == syscall.ENODEV {
		return usb.OK
	}
	return nativeCode(-int32(e))
}

func (s *Session) CancelRequest(token usb.Token) usb.Code {
	if c := s.pool.Cancel(token); c != usb.OK {
		return c
	}
	return s.Cancel(token)
}

// Poll reaps all available outcomes and performs copyback before retirement.
// ENODEV is terminal only after the kernel has returned all completed URBs.
func (s *Session) Poll() (int, error) {
	if s.closed {
		return 0, usb.InvalidState
	}
	if s.disconnected && s.pending == 0 {
		return 0, usb.Disconnected
	}
	completed := 0
	for {
		cell := (*uintptr)(unsafe.Pointer(&s.arena[len(s.arena)-8]))
		*cell = 0
		_, e := s.ioctl(s.fd, ioctlReap, unsafe.Pointer(cell))
		s.last = e
		if e == syscall.EINTR {
			continue
		}
		if e == syscall.EAGAIN {
			if s.disconnected && s.pending == 0 {
				if err := s.removePollFD(); err != nil {
					return completed, errors.Join(usb.Disconnected, err)
				}
				return completed, usb.Disconnected
			}
			return completed, nil
		}
		if e == syscall.ENODEV {
			s.disconnected = true
			s.pool.StopAccepting()
			var cleanupErr error
			if !s.detached {
				if code := s.host.state.Detach(s.attachment); code != usb.OK {
					cleanupErr = errors.Join(cleanupErr, code)
				} else {
					s.detached = true
				}
			}
			if s.pending != 0 {
				return completed, cleanupErr
			}
			if err := s.removePollFD(); err != nil {
				cleanupErr = errors.Join(cleanupErr, err)
			}
			if cleanupErr != nil {
				return completed, errors.Join(usb.Disconnected, cleanupErr)
			}
			return completed, usb.Disconnected
		}
		pointer := *cell
		if e != 0 {
			return completed, e
		}
		base := uintptr(unsafe.Pointer(&s.arena[0]))
		if pointer < base ||
			pointer >= base+uintptr(len(s.requests)*s.stride) ||
			(pointer-base)%uintptr(s.stride) != 0 {
			s.closing = true
			s.pool.StopAccepting()
			return completed, usb.AdapterFault
		}
		slot := int((pointer - base) / uintptr(s.stride))
		r := &s.requests[slot]
		if !r.pending {
			s.closing = true
			s.pool.StopAccepting()
			return completed, usb.AdapterFault
		}
		c := s.finish(slot)
		completed++
		if c != usb.OK {
			s.closing = true
			s.pool.StopAccepting()
			return completed, c
		}
	}
}

func (s *Session) removePollFD() error {
	if s.epoll < 0 || s.fd < 0 {
		return nil
	}
	err := syscall.EpollCtl(s.epoll, syscall.EPOLL_CTL_DEL, s.fd, nil)
	if err == syscall.ENOENT || err == syscall.EBADF {
		return nil
	}
	return err
}

func (s *Session) finish(slot int) usb.Code {
	r := &s.requests[slot]
	u := s.urb(slot)
	result := usb.Result{
		Bytes:  int(u.Actual),
		Status: nativeCode(u.Status),
		Cause:  int64(u.Status),
	}
	data := s.payload(slot)[r.offset:]
	valid := result.Bytes >= 0 && result.Bytes <= len(r.buffer)
	if r.packets > 0 {
		frames := s.frames(slot, r.packets)
		result.Packets = s.packetResults[:r.packets]
		sum, offset := 0, 0
		for i, frame := range frames {
			n := int(frame.Actual)
			length := int(frame.Length)
			if n > length || length > len(r.buffer)-offset {
				valid = false
				n = 0
				length = 0
			}
			result.Packets[i] = usb.PacketResult{
				Bytes:  n,
				Status: nativeCode(frame.Status),
				Cause:  int64(frame.Status),
			}
			if r.direction == usb.In && n > 0 {
				copy(r.buffer[offset:offset+n], data[offset:offset+n])
			}
			sum += n
			offset += length
		}
		if sum != result.Bytes {
			valid = false
		}
	} else if valid && r.direction == usb.In {
		copy(r.buffer[:result.Bytes], data[:result.Bytes])
	}
	if !valid {
		result.Status = usb.AdapterFault
	}
	recorded := s.pool.Record(r.token, result)
	retired := s.pool.Retire(r.token)
	*r = nativeRequest{}
	s.pending--
	if !valid || recorded != usb.OK || retired != usb.OK {
		return usb.AdapterFault
	}
	return usb.OK
}

// Wait waits for owner-drained native results, not device-side USB deadlines.
// A negative duration waits without a deadline. Zero performs only Poll.
func (s *Session) Wait(timeout time.Duration) (int, error) {
	n, err := s.Poll()
	if n != 0 || err != nil || timeout == 0 {
		return n, err
	}
	deadline := time.Time{}
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	var events [1]syscall.EpollEvent
	for {
		ms := -1
		if !deadline.IsZero() {
			left := time.Until(deadline)
			if left <= 0 {
				return 0, nil
			}
			// Round up so a submillisecond wait does not spin.
			rounded := left / time.Millisecond
			if left%time.Millisecond != 0 {
				rounded++
			}
			if rounded > 0x7fffffff {
				rounded = 0x7fffffff
			}
			ms = int(rounded)
		}
		count, e := syscall.EpollWait(s.epoll, events[:], ms)
		if e == syscall.EINTR {
			continue
		}
		if e != nil {
			return 0, e
		}
		if count == 0 {
			return 0, nil
		}
		return s.Poll()
	}
}

// Close stops acceptance, discards and reaps every accepted request, then
// closes.
// Unconsumed Pool results retain their Go data and packet storage after Close.
// On an unexpected drain error, native storage stays mapped for a safe retry.
func (s *Session) Close() error {
	if s.closed {
		return nil
	}
	s.closing = true
	s.pool.StopAccepting()
	for i := range s.requests {
		r := &s.requests[i]
		if r.pending {
			if c := s.pool.Cancel(
				r.token,
			); c != usb.OK &&
				c != usb.InvalidState {
				return c
			}
			if c := s.Cancel(r.token); c != usb.OK {
				return c
			}
		}
	}
	var closeErr error
	for s.pending > 0 {
		_, err := s.Wait(-1)
		if err != nil {
			if errors.Is(err, usb.Disconnected) && s.pending == 0 {
				if err != usb.Disconnected {
					closeErr = errors.Join(closeErr, err)
				}
				break
			}
			return err
		}
	}
	// Closing this file releases only its own usbfs claims.
	if s.fd >= 0 {
		fd := s.fd
		s.fd = -1 // Linux releases the descriptor even when close reports EINTR.
		closeErr = errors.Join(closeErr, syscall.Close(fd))
	}
	if !s.detached {
		if code := s.host.state.Detach(s.attachment); code != usb.OK {
			if closeErr == nil {
				return code
			}
			return errors.Join(closeErr, code)
		}
		s.detached = true
	}
	if s.epoll >= 0 {
		fd := s.epoll
		s.epoll = -1 // Linux releases the descriptor even when close reports EINTR.
		if err := syscall.Close(fd); err != nil {
			closeErr = errors.Join(closeErr, err)
		}
	}
	if s.arena != nil {
		if err := syscall.Munmap(s.arena); err != nil {
			return errors.Join(closeErr, err)
		}
		s.arena = nil
	}
	s.closed = true
	return closeErr
}
