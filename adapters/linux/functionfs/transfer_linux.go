//go:build linux && (amd64 || arm64 || arm)

package functionfs

import (
	"errors"
	"syscall"
	"unsafe"

	"github.com/ardnew/softusb/usb"
)

// Submit borrows buffer through Pool.Take or Pool.Release. OUT endpoints read
// from the host; IN endpoints write to it. OUT buffers must hold whole native
// packets. A zero-length IN submission is an explicit zero-length transfer.
func (s *Session) Submit(
	id usb.EndpointID,
	buffer []byte,
) (usb.Token, usb.Code) {
	if s.closed || s.closing || s.faulted || !s.enabled {
		return usb.Token{}, usb.InvalidState
	}
	if len(buffer) > s.maxTransfer {
		return usb.Token{}, usb.ShortBuffer
	}
	var ep *endpoint
	for i := range s.endpoints {
		if s.endpoints[i].info.ID == id {
			ep = &s.endpoints[i]
			break
		}
	}
	if ep == nil {
		return usb.Token{}, usb.Stale
	}
	read := id.Address.Direction() == usb.Out
	packet := int(ep.info.Descriptor.MaxPacketSize & 0x7ff)
	if read && (len(buffer) == 0 || packet == 0 || len(buffer)%packet != 0) {
		return usb.Token{}, usb.Unsupported
	}
	token, c := s.pool.Begin(id, buffer, 0, 1)
	if c != usb.OK {
		return usb.Token{}, c
	}
	slot := int(token.Slot)
	if !read {
		copy(s.queue.buffer(slot, len(buffer)), buffer)
	}
	accepted, err := s.queue.submit(
		slot,
		ep.fd,
		read,
		len(buffer),
		token.Generation,
	)
	if !accepted {
		if c := s.pool.ResolveSubmit(token, false); c != usb.OK {
			s.lastError = s.fail(errors.Join(err, c))
		} else {
			s.lastError = err
		}
		return usb.Token{}, nativeCode(err)
	}
	s.requests[slot] = request{
		active: true,
		token:  token,
		buffer: buffer,
		read:   read,
	}
	c = s.pool.ResolveSubmit(token, true)
	if c != usb.OK {
		s.lastError = s.fail(c)
	}
	return token, c
}

// Poll observes native completion, performs OUT copyback, then retires
// ownership.
// A negative AIO result reports an errno but no byte count; Bytes is zero, not
// evidence that a peer observed no data. Cause retains the negative native
// result.
func (s *Session) Poll() (int, error) {
	if s.closed {
		return 0, usb.InvalidState
	}
	// Drain notification BEFORE the ring: draining afterward can consume a new
	// completion signal after the last empty ring check and lose its wakeup.
	if err := s.queue.drainSignal(); err != nil {
		return 0, err
	}
	count := 0
	for {
		event, ready, err := s.queue.poll()
		if err != nil {
			return count, err
		}
		if !ready {
			break
		}
		if err = s.complete(event); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

func (s *Session) complete(event aioEvent) error {
	base := uint64(uintptr(unsafe.Pointer(&s.queue.blocks[0])))
	if event.Object < base || (event.Object-base)%64 != 0 ||
		(event.Object-base)/64 >= uint64(len(s.requests)) {
		return s.fail(usb.AdapterFault)
	}
	slot := int((event.Object - base) / 64)
	r := &s.requests[slot]
	if !r.active || r.token.Generation != event.Data || event.Result2 != 0 {
		return s.fail(usb.AdapterFault)
	}
	result := usb.Result{Status: usb.OK}
	if event.Result < 0 {
		if event.Result < -4095 {
			return s.fail(usb.AdapterFault)
		}
		result.Status = nativeCode(syscall.Errno(-event.Result))
		result.Cause = event.Result
	} else {
		if event.Result > int64(len(r.buffer)) {
			return s.fail(usb.AdapterFault)
		}
		result.Bytes = int(event.Result)
		if r.read {
			copy(r.buffer[:result.Bytes], s.queue.buffer(slot, result.Bytes))
		}
	}
	if c := s.pool.Record(r.token, result); c != usb.OK {
		return s.fail(c)
	}
	if c := s.pool.Retire(r.token); c != usb.OK {
		return s.fail(c)
	}
	*r = request{}
	return nil
}

func (s *Session) CancelRequest(token usb.Token) error {
	if s.closed {
		return usb.InvalidState
	}
	if c := s.pool.Cancel(token); c != usb.OK {
		return c
	}
	if int(token.Slot) >= len(s.requests) {
		return usb.Stale
	}
	r := &s.requests[token.Slot]
	// Terminal Pool results stay readable; there is no remaining native
	// request.
	if !r.active || r.token != token {
		return nil
	}
	event, ready, err := s.queue.cancel(int(token.Slot))
	if err != nil {
		s.lastError = err
		return err
	}
	if ready {
		return s.complete(event)
	}
	return nil
}

func (s *Session) drainRequests() error {
	for i := range s.requests {
		if s.requests[i].active {
			if err := s.CancelRequest(s.requests[i].token); err != nil {
				return err
			}
		}
	}
	for {
		if _, err := s.Poll(); err != nil {
			return err
		}
		active := false
		for i := range s.requests {
			if s.requests[i].active {
				active = true
				break
			}
		}
		if !active {
			return nil
		}
		// Only endpoint completion is needed here. EP0 lifecycle notifications
		// must
		// remain unread until the owner has finished the current transition.
		if err := s.queue.wait(); err != nil {
			return err
		}
	}
}

func nativeCode(err error) usb.Code {
	if err == nil {
		return usb.OK
	}
	switch err {
	case syscall.ECANCELED, syscall.ECONNRESET, syscall.ENOENT:
		return usb.Cancelled
	case syscall.ESHUTDOWN, syscall.ENODEV:
		return usb.Disconnected
	case syscall.ETIMEDOUT:
		return usb.TimedOut
	case syscall.EPIPE, syscall.EL2HLT:
		return usb.Stall
	case syscall.EAGAIN, syscall.EBUSY:
		return usb.Busy
	case syscall.ENOMEM, syscall.ENOSPC:
		return usb.Exhausted
	default:
		return usb.IOFailure
	}
}
