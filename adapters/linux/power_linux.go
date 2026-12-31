//go:build linux && (amd64 || arm64)

package linux

import (
	"github.com/ardnew/softusb/host"
	"github.com/ardnew/softusb/usb"
)

// PowerSupport reports operations enabled by this kernel's usbfs capabilities.
// Runtime-PM votes are file-description scoped, not device power switches.
func (s *Session) PowerSupport() host.PowerCapabilities {
	if s == nil || s.usable() != nil || s.capabilities&capSuspend == 0 {
		return host.PowerCapabilities{}
	}
	return host.PowerCapabilities{
		IdleScope: host.IdleFileVote, WaitForResume: true,
	}
}

func (s *Session) PeriodicSupport() host.PeriodicCapabilities {
	if s == nil || s.usable() != nil {
		return host.PeriodicCapabilities{}
	}
	return host.PeriodicCapabilities{
		Interrupt: true, IsochronousIN: true, IsochronousOUT: true,
		Scheduling: host.IsoASAP,
	}
}

// SetIdleAllowed releases (true) or reacquires (false) this usbfs file's active
// runtime-PM vote. Reacquiring autoresumes the device if necessary. Releasing
// does not force suspension: other owners and the system's policy still apply.
// It does not change sysfs policy, remote-wakeup features, electrical power, or
// transfer ownership. Stop and drain streams before choosing to permit idle;
// reacquire the vote before I/O that requires an active device.
func (s *Session) SetIdleAllowed(allow bool) error {
	if err := s.usable(); err != nil {
		return err
	}
	if s.capabilities&capSuspend == 0 {
		return usb.Unsupported
	}
	operation := uintptr(ioctlForbidSuspend)
	if allow {
		operation = ioctlAllowSuspend
	}
	_, e := s.ioctl(s.fd, operation, nil)
	if e != 0 {
		s.last = e
		return e
	}
	return nil
}

// WaitForResume waits for the kernel's resume notification, then reacquires
// this file's active runtime-PM vote. It does not initiate a remote wakeup and
// has no artificial timeout. Call it on the session's sole owner; an external
// resume, removal, or interrupt must end a pending wait. Native EINTR and other
// errno values are preserved. A newly opened file has no pending resume wait.
func (s *Session) WaitForResume() error {
	if err := s.usable(); err != nil {
		return err
	}
	if s.capabilities&capSuspend == 0 {
		return usb.Unsupported
	}
	_, e := s.ioctl(s.fd, ioctlWaitForResume, nil)
	if e != 0 {
		s.last = e
		return e
	}
	return nil
}
