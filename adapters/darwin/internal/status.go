package internal

import "github.com/ardnew/softusb/usb"

// NativeStatus classifies IOReturn without losing the caller's original cause.
// bridge.m asserts these external ABI values against the selected Apple SDK.
func NativeStatus(status int32) usb.Code {
	switch uint32(status) {
	case 0:
		return usb.OK
	case 0xe00002eb: // kIOReturnAborted
		return usb.Cancelled
	case 0xe00002c0, 0xe00002d9: // kIOReturnNoDevice, kIOReturnNotAttached
		return usb.Disconnected
	case 0xe00002d6, 0xe0004051: // kIOReturnTimeout, kIOUSBTransactionTimeout
		return usb.TimedOut
	case 0xe000404f: // kIOUSBPipeStalled
		return usb.Stall
	case 0xe00002bd, 0xe00002ec: // kIOReturnNoMemory, kIOReturnNoBandwidth
		return usb.Exhausted
	case 0xe00002d5: // kIOReturnBusy
		return usb.Busy
	default:
		return usb.IOFailure
	}
}
