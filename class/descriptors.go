package class

import "github.com/ardnew/softusb/usb"

// HIDDescriptor marshals the nine-byte HID descriptor using the actual borrowed
// report-descriptor length, never a duplicated caller-supplied length.
type HIDDescriptor struct {
	BCDHID           uint16
	CountryCode      uint8
	ReportDescriptor []byte
}

func (d HIDDescriptor) ReportLength() uint16 {
	if len(d.ReportDescriptor) > 0xffff {
		return 0
	}
	return uint16(len(d.ReportDescriptor))
}

func (d HIDDescriptor) MarshalTo(dst []byte) usb.Code {
	if len(dst) < 9 {
		return usb.ShortBuffer
	}
	if len(d.ReportDescriptor) == 0 || len(d.ReportDescriptor) > 0xffff {
		return usb.Malformed
	}
	dst[0], dst[1] = 9, 0x21
	dst[2], dst[3] = byte(d.BCDHID), byte(d.BCDHID>>8)
	dst[4], dst[5], dst[6] = d.CountryCode, 1, 0x22
	dst[7], dst[8] = byte(
		len(d.ReportDescriptor),
	), byte(
		len(d.ReportDescriptor)>>8,
	)
	return usb.OK
}

// CDCDescriptors contains functional descriptor values for one ACM function.
// MarshalTo writes the contiguous 19-byte sequence directly to caller storage.
type CDCDescriptors struct {
	BCDCDC                          uint16
	ControlInterface, DataInterface uint8
	CallManagementCapabilities      uint8
	ACMCapabilities                 uint8
	ACM                             *CDCACM
}

func (d CDCDescriptors) Validate() usb.Code {
	if d.ControlInterface == d.DataInterface || d.BCDCDC == 0 {
		return usb.Malformed
	}
	if d.CallManagementCapabilities != 0 {
		return usb.Unsupported
	}
	if d.ACMCapabilities&^uint8(0x0f) != 0 {
		return usb.Malformed
	}
	if d.ACM == nil {
		return usb.InvalidState
	}
	if d.ACM.ControlInterface != d.ControlInterface {
		return usb.Malformed
	}
	return d.ACM.ValidateCapabilities(d.ACMCapabilities)
}

func (d CDCDescriptors) MarshalTo(dst []byte) usb.Code {
	if code := d.Validate(); code != usb.OK {
		return code
	}
	if len(dst) < 19 {
		return usb.ShortBuffer
	}
	dst[0], dst[1], dst[2] = 5, 0x24, 0x00
	dst[3], dst[4] = byte(d.BCDCDC), byte(d.BCDCDC>>8)
	dst[5], dst[6], dst[7] = 5, 0x24, 0x01
	dst[8], dst[9] = d.CallManagementCapabilities, d.DataInterface
	dst[10], dst[11], dst[12], dst[13] = 4, 0x24, 0x02, d.ACMCapabilities
	dst[14], dst[15], dst[16], dst[17], dst[18] = 5, 0x24, 0x06, d.ControlInterface, d.DataInterface
	return usb.OK
}

// ValidateCapabilities ensures advertised ACM requests have matching real
// consumers. COMM_FEATURE and network-connection notification are unsupported.
func (c *CDCACM) ValidateCapabilities(capabilities uint8) usb.Code {
	if c == nil {
		return usb.InvalidState
	}
	if capabilities&^uint8(0x0f) != 0 {
		return usb.Malformed
	}
	if capabilities&(1|8) != 0 {
		return usb.Unsupported
	}
	if capabilities&2 != 0 &&
		(c.SetLineCoding == nil || c.SetControlLineState == nil) {
		return usb.Unsupported
	}
	if capabilities&4 != 0 && c.SendBreak == nil {
		return usb.Unsupported
	}
	return usb.OK
}
