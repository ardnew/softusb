//go:build darwin && cgo

package darwin

import "github.com/ardnew/softusb/usb"

// Interfaces returns every interface alternate setting in the confirmed active
// configuration, in descriptor order. It does not open or claim an interface.
func (s *Session) Interfaces() ([]usb.InterfaceDescriptor, usb.Code) {
	if s == nil || s.closed || s.configValue == 0 {
		return nil, usb.InvalidState
	}
	interfaces := make([]usb.InterfaceDescriptor, 0, s.configView.Interfaces())
	for ordinal := uint32(0); ordinal <= 0xffff; ordinal++ {
		descriptor, ok := s.configView.InterfaceAt(uint16(ordinal))
		if !ok {
			return interfaces, usb.OK
		}
		interfaces = append(interfaces, descriptor)
	}
	return nil, usb.Malformed
}
