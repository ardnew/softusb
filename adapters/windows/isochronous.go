package windows

import "github.com/ardnew/softusb/usb"

// WinUSB packetizes one read at MaximumBytesPerInterval and accepts full
// frames.
func validateIsoSchedule(
	speed usb.Speed,
	interval byte,
	maximum uint32,
	lengths []uint32,
	bufferBytes int,
) usb.Code {
	quantum, limit := 0, 0
	switch speed {
	case usb.Full:
		if interval != 1 {
			return usb.Unsupported
		}
		quantum, limit = 1, 255
	case usb.High:
		if interval < 1 || interval > 4 {
			return usb.Unsupported
		}
		quantum, limit = 1<<(4-interval), 1024
	default:
		return usb.Unsupported
	}
	if maximum == 0 || len(lengths) == 0 || len(lengths) > limit ||
		len(lengths)%quantum != 0 ||
		bufferBytes < 0 {
		return usb.Malformed
	}
	var total uint64
	for _, length := range lengths {
		if length != maximum {
			return usb.Malformed
		}
		total += uint64(length)
	}
	if total != uint64(bufferBytes) {
		return usb.Malformed
	}
	return usb.OK
}

func usbdCode(status uint32) usb.Code {
	switch status {
	case 0:
		return usb.OK
	case 0xc0000004:
		return usb.Stall // USBD_STATUS_STALL_PID
	case 0xc0010000:
		return usb.Cancelled // USBD_STATUS_CANCELED
	case 0xc0020000, 0xc0040000, 0xc0050000:
		// USBD_STATUS_ISO_NOT_ACCESSED_BY_HW, USBD_STATUS_ISO_NA_LATE_USBPORT,
		// and USBD_STATUS_ISO_NOT_ACCESSED_LATE.
		return usb.MissedService
	default:
		return usb.IOFailure
	}
}
