//go:build linux && (amd64 || arm64 || arm)

package functionfs

import (
	"errors"
	"syscall"

	"github.com/ardnew/softusb/device"
	"github.com/ardnew/softusb/usb"
)

// Handler deliberately does not implement [device.Handler]. Control applies
// fallible no-data actions before native acknowledgment. ReceivedOUT observes
// data after the kernel's OUT exchange and cannot veto its Status stage.
// Neither callback may retain scratch or received data. SETUP.Index is the
// kernel-translated local interface; high entity bits are not preserved.
type Handler interface {
	Control(usb.Setup, []byte) (device.Reply, usb.Code)
	ReceivedOUT(usb.Setup, []byte)
}
type ControlResult struct {
	Setup       usb.Setup
	Bytes       int
	Rejected    bool
	HandlerCode usb.Code
}

// Service handles the SETUP most recently returned by NextEvent. FunctionFS,
// not this owner, executes the bus stages. EINTR/EIDRM remain native errors:
// successful application actions do not prove successful USB acknowledgment.
func (s *Session) Service(handler Handler) (ControlResult, error) {
	result := ControlResult{Setup: s.setup}
	if s.closed || !s.pending {
		return result, usb.InvalidState
	}
	if s.serviced {
		return result, usb.Busy
	}
	s.serviced = true
	setup := s.setup
	kind := setup.RequestType & 0x60
	allowed := setup.RequestType&31 == 1 &&
		int(setup.Index) < s.image.Interfaces &&
		(kind == 0x20 || kind == 0x40 || kind == 0 && setup.RequestType&0x80 != 0 && setup.Request == 6)
	if handler == nil || !allowed ||
		setup.RequestType&0x80 == 0 && int(setup.Length) > len(s.scratch) {
		result.HandlerCode = usb.Unsupported
		return s.reject(result)
	}
	reply, code := handler.Control(setup, s.scratch)
	result.HandlerCode = code
	if code != usb.OK {
		return s.reject(result)
	}
	switch reply.Kind {
	case device.NoData:
		if setup.Length != 0 {
			result.HandlerCode = usb.Malformed
			return s.reject(result)
		}
		s.pending = false
		var n int
		var err error
		if setup.RequestType&0x80 != 0 {
			n, err = s.write(s.ep0, nil)
		} else {
			n, err = s.read(s.ep0, nil)
		}
		if err != nil {
			return result, s.controlError(err)
		}
		if n != 0 {
			return result, s.fail(usb.AdapterFault)
		}
	case device.DataIN:
		if setup.RequestType&0x80 == 0 {
			result.HandlerCode = usb.Malformed
			return s.reject(result)
		}
		data := reply.Data
		if len(data) > int(setup.Length) {
			data = data[:setup.Length]
		}
		s.pending = false
		n, err := s.write(s.ep0, data)
		if err != nil {
			return result, s.controlError(err)
		}
		if n < 0 || n > len(data) {
			return result, s.fail(usb.AdapterFault)
		}
		result.Bytes = n
		if n != len(data) {
			return result, syscall.EIO
		}
	case device.DataOUT:
		if setup.RequestType&0x80 != 0 || setup.Length == 0 {
			result.HandlerCode = usb.Malformed
			return s.reject(result)
		}
		s.pending = false
		data := s.scratch[:setup.Length]
		n, err := s.read(s.ep0, data)
		if err != nil {
			return result, s.controlError(err)
		}
		if n < 0 || n > len(data) {
			return result, s.fail(usb.AdapterFault)
		}
		// v6.12 can copy the requested span even after a short receive. Never
		// expose bytes outside the native actual count in a later scratch
		// borrow.
		clear(data[n:])
		result.Bytes = n
		handler.ReceivedOUT(setup, data[:n])
	default:
		result.HandlerCode = usb.Malformed
		return s.reject(result)
	}
	return result, nil
}

// Reject performs the native wrong-direction operation that stalls EP0.
// EL2HLT confirms that operation; EIDRM instead means the SETUP was replaced.
func (s *Session) Reject() (ControlResult, error) {
	result := ControlResult{Setup: s.setup, HandlerCode: usb.Unsupported}
	if s.closed || !s.pending {
		return result, usb.InvalidState
	}
	return s.reject(result)
}

func (s *Session) reject(result ControlResult) (ControlResult, error) {
	s.pending = false
	var n int
	var err error
	if s.setup.RequestType&0x80 != 0 {
		n, err = s.read(s.ep0, nil)
	} else {
		n, err = s.write(s.ep0, nil)
	}
	if err == syscall.EL2HLT {
		result.Rejected = true
		return result, nil
	}
	if err != nil {
		return result, s.controlError(err)
	}
	// A success is not evidence of a stall; do not fabricate protocol
	// rejection.
	_ = n
	return result, s.fail(usb.AdapterFault)
}

// Recover native pending state after an interrupted or rejected operation. A
// failed syscall may leave SETUP pending; reading events then would instead
// perform data I/O. Never rerun a fallible handler to retry an applied action.
func (s *Session) controlError(err error) error {
	if err == syscall.EIDRM {
		return err
	}
	if s.probe == nil {
		s.pending = true
		return err
	}
	pending, probeErr := s.probe()
	if probeErr != nil {
		s.pending = true
		return s.fail(errors.Join(err, probeErr))
	}
	s.pending = pending
	return err
}
