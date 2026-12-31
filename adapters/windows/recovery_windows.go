//go:build windows && (amd64 || arm64)

package windows

import "github.com/ardnew/softusb/usb"

// ClearHalt resets the native pipe and toggle only after its requests retire.
func (s *Session) ClearHalt(id usb.EndpointID) error {
	if err := s.usable(); err != nil {
		return err
	}
	ep, code := s.endpoint(id)
	if code != usb.OK {
		return code
	}
	if ep.descriptor.TransferType() != usb.Bulk &&
		ep.descriptor.TransferType() != usb.Interrupt {
		return usb.Unsupported
	}
	for i := range s.requests {
		r := &s.requests[i]
		if r.active &&
			(r.control || (r.interfaceHandle == ep.interfaceHandle && r.pipeID == ep.pipeID)) {
			return usb.Busy
		}
	}
	ok, native := callBool(
		pWinUsbResetPipe,
		ep.interfaceHandle,
		uintptr(ep.pipeID),
	)
	if !ok {
		s.last = native
		return winError("WinUsb_ResetPipe", "WinUSB", native)
	}
	s.last = 0
	return nil
}
