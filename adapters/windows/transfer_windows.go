//go:build windows && (amd64 || arm64)

package windows

import (
	"unsafe"

	"github.com/ardnew/softusb/host"
	"github.com/ardnew/softusb/usb"
)

var _ interface {
	NativeUnits(usb.EndpointID, int, int) (uint32, usb.Code)
	Submit(usb.Token, usb.EndpointID, []byte, int) usb.Code
	Cancel(usb.Token) usb.Code
} = (*Session)(nil)

func submissionAccepted(
	ok bool,
	code uint32,
) bool {
	return ok || code == errorIOPending
}

// NativeUnits reserves one stable native operation per logical request.
// SubmitIso supplies the packet layout; Runtime.Submit cannot infer it.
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
		if !isochDirectionSupported(id.Address) {
			return 0, usb.Unsupported
		}
		if packets == 0 || len(s.isoInput) != packets {
			return 0, usb.Unsupported
		}
		if c := validateIsoSchedule(
			s.info.Speed,
			ep.descriptor.Interval,
			ep.maximumBytesPerInterval,
			s.isoInput,
			bytes,
		); c != usb.OK {
			return 0, c
		}
		return 1, usb.OK
	}
	if packets != 0 {
		return 0, usb.Malformed
	}
	if ep.descriptor.TransferType() != usb.Bulk &&
		ep.descriptor.TransferType() != usb.Interrupt {
		return 0, usb.Unsupported
	}
	return 1, usb.OK
}

// WinUSB reports zero byte counts for isoch writes and provides no per-packet
// failure length. Pool PacketResult has no unknown-length state, so OUT is
// unsupported.
func isochDirectionSupported(address usb.EndpointAddress) bool {
	return address.Direction() == usb.In
}

// Submit is the [host.Driver] endpoint boundary. Call it through Runtime.Submit.
func (s *Session) Submit(
	token usb.Token,
	id usb.EndpointID,
	buffer []byte,
	packets int,
) usb.Code {
	s.last = 0
	ep, c := s.endpoint(id)
	if c != usb.OK {
		return c
	}
	if packets != 0 {
		return s.submitIso(token, id, buffer, ep)
	}
	return s.submitEndpoint(token, id, buffer, ep)
}

func (s *Session) submitEndpoint(
	token usb.Token,
	id usb.EndpointID,
	buffer []byte,
	ep *endpoint,
) usb.Code {
	if int(token.Slot) >= len(s.requests) {
		return usb.Exhausted
	}
	slot := int(token.Slot)
	if s.requests[slot].active {
		return usb.Busy
	}
	index := slot
	if code := resetEvent(s.events[index]); code != 0 {
		s.last = code
		return win32Code(code)
	}
	op := &s.operations[index]
	prepareOperation(op, slot, ep.interfaceHandle, s.events[index])
	payload := unsafe.Add(s.payload, slot*s.limits.TransferBytes)
	direction := id.Address.Direction()
	if direction == usb.Out && len(buffer) > 0 {
		copy(
			unsafe.Slice((*byte)(payload), len(buffer)),
			buffer,
		)
	}
	var ok bool
	var code uint32
	if direction == usb.In {
		ok, code = readPipe(
			ep.interfaceHandle,
			ep.pipeID,
			uintptr(payload),
			uint32(len(buffer)),
			op.overlapped,
		)
	} else {
		ok, code = writePipe(
			ep.interfaceHandle,
			ep.pipeID,
			uintptr(payload),
			uint32(len(buffer)),
			op.overlapped,
		)
	}
	if !submissionAccepted(ok, code) {
		if code == 0 {
			code = errorInvalidData
		}
		s.last = code
		return win32Code(code)
	}
	s.requests[slot] = nativeRequest{
		active:          true,
		token:           token,
		buffer:          buffer,
		direction:       direction,
		transferType:    ep.descriptor.TransferType(),
		interfaceNumber: ep.interfaceNumber,
		interfaceHandle: ep.interfaceHandle,
		pipeID:          ep.pipeID,
	}
	op.active = true
	s.pending++
	return usb.OK
}

func prepareOperation(op *nativeOperation, request int, iface, event uintptr) {
	*op.overlapped = winOverlapped{Event: event}
	op.request = request
	op.interfaceHandle = iface
	op.active = false
}

func (s *Session) submitIso(
	token usb.Token,
	id usb.EndpointID,
	buffer []byte,
	ep *endpoint,
) usb.Code {
	if !isochDirectionSupported(id.Address) {
		return usb.Unsupported
	}
	if int(token.Slot) >= len(s.requests) {
		return usb.Exhausted
	}
	slot := int(token.Slot)
	if s.requests[slot].active {
		return usb.Busy
	}
	if slot >= len(ep.isochRegistrations) || ep.isochRegistrations[slot] == 0 {
		return usb.InvalidState
	}
	if code := resetEvent(s.events[slot]); code != 0 {
		s.last = code
		return win32Code(code)
	}
	op := &s.operations[slot]
	prepareOperation(op, slot, ep.interfaceHandle, s.events[slot])
	lengths := s.isoInput
	start := slot * s.limits.IsoPackets
	copy(s.requestLengths[start:start+len(lengths)], lengths)
	offset := uint32(0)
	descriptors := unsafe.Slice(op.descriptor, len(lengths))
	for i := range descriptors {
		descriptors[i] = usbdIsoPacketDescriptor{
			Offset: offset,
			Status: 0xc000000f,
		} // USBD_STATUS_NOT_ACCESSED
		offset += lengths[i]
	}
	ok, code := readIsochAsap(
		ep.isochRegistrations[slot],
		0,
		uint32(len(buffer)),
		s.isoContinueStream,
		uint32(len(lengths)),
		op.descriptor,
		op.overlapped,
	)
	// ContinueStream is a native no-gap admission constraint. Preserve its
	// rejection; retrying with the flag cleared would silently permit gaps.
	if !submissionAccepted(ok, code) {
		if code == 0 {
			code = errorInvalidData
		}
		s.last = code
		return win32Code(code)
	}
	s.requests[slot] = nativeRequest{
		active:          true,
		token:           token,
		buffer:          buffer,
		direction:       usb.In,
		transferType:    usb.Isochronous,
		interfaceNumber: ep.interfaceNumber,
		interfaceHandle: ep.interfaceHandle,
		pipeID:          ep.pipeID,
		packetCount:     len(lengths),
	}
	op.active = true
	s.pending++
	return usb.OK
}

// SubmitIso requires one length per packet. The caller supplies each packet's
// exact byte count; no native frame layout is inferred from a packet count.
// continueStream asks WinUSB to reject scheduling that would drop frames.
func (s *Session) SubmitIso(
	id usb.EndpointID,
	buffer []byte,
	lengths []uint32,
	continueStream bool,
) (usb.Token, usb.Code) {
	if len(lengths) == 0 {
		return usb.Token{}, usb.Malformed
	}
	s.isoInput = lengths
	s.isoContinueStream = continueStream
	token, c := s.Runtime.Submit(id, buffer, len(lengths))
	s.isoInput = nil
	s.isoContinueStream = false
	return token, c
}

// PeriodicSupport reports WinUSB's interrupt and isochronous IN entry points.
// WinUSB exposes ASAP scheduling and its native no-gap continuation check, but
// no explicit-frame schedule or isochronous OUT packet results.
func (s *Session) PeriodicSupport() host.PeriodicCapabilities {
	interrupt := pWinUsbReadPipe.Find() == nil && pWinUsbWritePipe.Find() == nil
	return periodicCapabilities(interrupt, isochAvailable())
}

func (s *Session) controlTarget(setup usb.Setup) (uintptr, uint8, error) {
	recipient := setup.RequestType & 0x1f
	switch recipient {
	case 0:
		return s.defaultInterface, 0, nil
	case 1:
		number := uint8(setup.Index)
		iface := s.interfaces[number]
		if !iface.claimed {
			return 0, 0, usb.InvalidState
		}
		return iface.handle, number, nil
	case 2:
		address := usb.EndpointAddress(uint8(setup.Index))
		if !address.Valid() {
			return 0, 0, usb.Malformed
		}
		if address.Number() == 0 {
			return s.defaultInterface, 0, nil
		}
		for i := range s.endpoints {
			ep := &s.endpoints[i]
			if !ep.id.Valid() || ep.id.Address != address {
				continue
			}
			if c := s.host.state.ValidateEndpoint(ep.id); c != usb.OK {
				return 0, 0, c
			}
			return ep.interfaceHandle, ep.interfaceNumber, nil
		}
		return 0, 0, usb.InvalidState
	default:
		return 0, 0, usb.Unsupported
	}
}

// SubmitControl reserves endpoint zero in Pool before native acceptance. Device
// requests use the default interface handle; interface/endpoint requests
// require
// the corresponding explicit local claim. Standard state-changing OUT requests
// are not sent by this adapter.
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
	if setup.RequestType&0x60 == 0x60 || setup.RequestType&0x1f > 2 {
		return usb.Token{}, usb.Unsupported
	}
	if setup.RequestType&0x60 == 0 &&
		(setup.RequestType&0x80 == 0 || (setup.Request != 0 && setup.Request != 6 && setup.Request != 8 && setup.Request != 10 && setup.Request != 12)) {
		return usb.Token{}, usb.Unsupported
	}
	handle, number, err := s.controlTarget(setup)
	if err != nil {
		return usb.Token{}, err.(usb.Code)
	}
	if handle == 0 {
		return usb.Token{}, usb.InvalidState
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
	native := s.submitControl(token, id, setup, buffer, handle, number)
	c = s.pool.ResolveSubmit(token, native == usb.OK)
	if c != usb.OK {
		return token, c
	}
	if native != usb.OK {
		return usb.Token{}, native
	}
	return token, usb.OK
}

func (s *Session) submitControl(
	token usb.Token,
	id usb.EndpointID,
	setup usb.Setup,
	buffer []byte,
	handle uintptr,
	number uint8,
) usb.Code {
	if int(token.Slot) >= len(s.requests) {
		return usb.Exhausted
	}
	slot := int(token.Slot)
	if s.requests[slot].active {
		return usb.Busy
	}
	index := slot
	if code := resetEvent(s.events[index]); code != 0 {
		s.last = code
		return win32Code(code)
	}
	op := &s.operations[index]
	prepareOperation(op, slot, handle, s.events[index])
	payload := unsafe.Add(s.payload, slot*s.limits.TransferBytes)
	if setup.RequestType&0x80 == 0 && len(buffer) > 0 {
		copy(
			unsafe.Slice((*byte)(payload), len(buffer)),
			buffer,
		)
	}
	var setupBytes [8]byte
	if c := setup.MarshalTo(setupBytes[:]); c != usb.OK {
		return c
	}
	ok, code := controlTransfer(
		handle,
		setupBytes,
		uintptr(payload),
		uint32(len(buffer)),
		op.overlapped,
	)
	if !submissionAccepted(ok, code) {
		if code == 0 {
			code = errorInvalidData
		}
		s.last = code
		return win32Code(code)
	}
	direction := usb.Out
	if setup.RequestType&0x80 != 0 {
		direction = usb.In
	}
	s.requests[slot] = nativeRequest{
		active:          true,
		token:           token,
		buffer:          buffer,
		direction:       direction,
		transferType:    usb.Control,
		interfaceNumber: number,
		interfaceHandle: handle,
		control:         true,
	}
	op.active = true
	s.pending++
	return usb.OK
}

func (s *Session) Cancel(token usb.Token) usb.Code {
	if s.closed {
		return usb.InvalidState
	}
	if int(token.Slot) >= len(s.requests) {
		return usb.Stale
	}
	r := &s.requests[token.Slot]
	if !r.active || r.token != token {
		return usb.Stale
	}
	if r.control {
		for i := range s.operations {
			op := &s.operations[i]
			if !op.active || op.request != int(token.Slot) {
				continue
			}
			code := cancelIo(s.file, op.overlapped)
			if code == 0 || code == errorNotFound {
				continue
			}
			s.last = code
			if code == errorDeviceNotConnected {
				return usb.OK
			}
			return win32Code(code)
		}
		return usb.OK
	}
	code := abortPipe(r.interfaceHandle, r.pipeID)
	if code == 0 || code == errorNotFound || code == errorDeviceNotConnected {
		return usb.OK
	}
	s.last = code
	return win32Code(code)
}

// CancelRequest records stop intent before requesting native cancellation.
func (s *Session) CancelRequest(token usb.Token) usb.Code {
	if code := s.pool.Cancel(token); code != usb.OK {
		return code
	}
	return s.Cancel(token)
}

func (s *Session) cancelAll() error {
	var first uint32
	type pipeKey struct {
		handle uintptr
		pipe   uint8
	}
	var aborted [maximumWaitObjects]pipeKey
	abortedCount := 0
	for slot := range s.requests {
		r := &s.requests[slot]
		if !r.active {
			continue
		}
		if r.control {
			for i := range s.operations {
				op := &s.operations[i]
				if !op.active || op.request != slot {
					continue
				}
				code := cancelIo(s.file, op.overlapped)
				if code != 0 && code != errorNotFound &&
					code != errorDeviceNotConnected &&
					first == 0 {
					first = code
				}
			}
			continue
		}
		seen := false
		for i := range aborted[:abortedCount] {
			if aborted[i].handle == r.interfaceHandle &&
				aborted[i].pipe == r.pipeID {
				seen = true
				break
			}
		}
		if seen {
			continue
		}
		code := abortPipe(r.interfaceHandle, r.pipeID)
		if code != 0 && code != errorNotFound &&
			code != errorDeviceNotConnected &&
			first == 0 {
			first = code
		}
		if abortedCount < len(aborted) {
			aborted[abortedCount] = pipeKey{
				handle: r.interfaceHandle,
				pipe:   r.pipeID,
			}
			abortedCount++
		}
	}
	if first != 0 {
		s.last = first
		return winError("cancel pending WinUSB transfers", "Win32", first)
	}
	return nil
}
