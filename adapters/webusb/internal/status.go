package internal

import "github.com/ardnew/softusb/usb"

const (
	CauseOK int64 = iota
	CauseStall
	CauseBabble
	CauseNetworkError
	CauseNotFoundError
	CauseSecurityError
	CauseInvalidStateError
	CauseAbortError
	CauseNotSupportedError
	CauseDataError
	CauseInvalidAccessError
	CauseUnknown
)

func TransferStatus(status string) (usb.Code, int64) {
	switch status {
	case "ok":
		return usb.OK, CauseOK
	case "stall":
		return usb.Stall, CauseStall
	case "babble":
		return usb.Malformed, CauseBabble
	default:
		return usb.IOFailure, CauseUnknown
	}
}

func DOMExceptionStatus(name string) (usb.Code, int64) {
	switch name {
	case "NetworkError":
		return usb.Disconnected, CauseNetworkError
	case "NotFoundError":
		return usb.Disconnected, CauseNotFoundError
	case "SecurityError":
		return usb.Unsupported, CauseSecurityError
	case "InvalidStateError":
		return usb.InvalidState, CauseInvalidStateError
	case "AbortError":
		return usb.Cancelled, CauseAbortError
	case "NotSupportedError":
		return usb.Unsupported, CauseNotSupportedError
	case "DataError":
		return usb.Malformed, CauseDataError
	case "InvalidAccessError":
		return usb.InvalidState, CauseInvalidAccessError
	default:
		return usb.IOFailure, CauseUnknown
	}
}

func CauseCode(cause int64) usb.Code {
	switch cause {
	case CauseOK:
		return usb.OK
	case CauseStall:
		return usb.Stall
	case CauseBabble, CauseDataError:
		return usb.Malformed
	case CauseNetworkError, CauseNotFoundError:
		return usb.Disconnected
	case CauseSecurityError, CauseNotSupportedError:
		return usb.Unsupported
	case CauseInvalidStateError, CauseInvalidAccessError:
		return usb.InvalidState
	case CauseAbortError:
		return usb.Cancelled
	default:
		return usb.IOFailure
	}
}
