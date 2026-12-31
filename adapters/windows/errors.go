package windows

import "github.com/ardnew/softusb/usb"

const (
	errorInvalidHandle      = 6
	errorFileNotFound       = 2
	errorGenFailure         = 31
	errorSemTimeout         = 121
	errorNoSuchDevice       = 433
	errorOperationAborted   = 995
	errorDeviceNotConnected = 1167
	errorTimeout            = 1460
	errorRequestAborted     = 1235
	errorIOPending          = 997
	errorIOIncomplete       = 996
	errorNoMoreItems        = 259
	errorNotFound           = 1168
)

// win32Code keeps native causes in Pool results while mapping stable USB
// outcomes.
func win32Code(code uint32) usb.Code {
	switch code {
	case 0:
		return usb.OK
	case errorOperationAborted, errorRequestAborted:
		return usb.Cancelled
	case errorSemTimeout, errorTimeout:
		return usb.TimedOut
	case errorFileNotFound, errorNoSuchDevice, errorDeviceNotConnected:
		return usb.Disconnected
	default:
		return usb.IOFailure
	}
}
