package host

import "github.com/ardnew/softusb/usb"

// Driver is the native acceptance boundary. Submit may synchronously marshal
// Record/Retire to the Pool before it returns. OK means accepted; every other
// code means rejected. Rejection after native events is an adapter fault.
// NativeUnits must include all request storage retained through handback.
// Cancel requests stopping; it never substitutes for a terminal native result.
// The implementation and runtime share one logical owner, not a callback lock.
type Driver interface {
	NativeUnits(endpoint usb.EndpointID, bytes, packets int) (uint32, usb.Code)
	Submit(
		token usb.Token,
		endpoint usb.EndpointID,
		buffer []byte,
		packets int,
	) usb.Code
	Cancel(token usb.Token) usb.Code
}

// Runtime connects authoritative host state and the bounded ownership pool.
// Driver/capability admission is performed before runtime construction.
// Native implementations live in separate adapter modules.
type Runtime struct {
	State  *State
	Pool   *usb.Pool
	Driver Driver
}

// Submit transfers the buffer lease only on native acceptance. AdapterFault
// returns the reservation token as well, because contradictory native events
// may require retirement before quarantined storage can safely be released.
func (r *Runtime) Submit(
	endpoint usb.EndpointID,
	buffer []byte,
	packets int,
) (usb.Token, usb.Code) {
	if r.State == nil || r.Pool == nil || r.Driver == nil {
		return usb.Token{}, usb.InvalidState
	}
	descriptor, c := r.State.EndpointDescriptor(endpoint)
	if c != usb.OK {
		return usb.Token{}, c
	}
	if packets < 0 ||
		(descriptor.TransferType() == usb.Isochronous) != (packets > 0) {
		return usb.Token{}, usb.Malformed
	}
	units, c := r.Driver.NativeUnits(endpoint, len(buffer), packets)
	if c != usb.OK {
		return usb.Token{}, c
	}
	token, c := r.Pool.Begin(endpoint, buffer, packets, units)
	if c != usb.OK {
		return usb.Token{}, c
	}
	native := r.Driver.Submit(token, endpoint, buffer, packets)
	c = r.Pool.ResolveSubmit(token, native == usb.OK)
	if c != usb.OK {
		return token, c
	}
	if native != usb.OK {
		return usb.Token{}, native
	}
	return token, usb.OK
}

func (r *Runtime) Cancel(token usb.Token) usb.Code {
	if r.Pool == nil || r.Driver == nil {
		return usb.InvalidState
	}
	if c := r.Pool.Cancel(token); c != usb.OK {
		return c
	}
	return r.Driver.Cancel(token)
}
