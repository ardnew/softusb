package internal

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestTransferStatus(t *testing.T) {
	tests := []struct {
		status string
		code   usb.Code
		cause  int64
	}{
		{"ok", usb.OK, CauseOK},
		{"stall", usb.Stall, CauseStall},
		{"babble", usb.Malformed, CauseBabble},
		{"", usb.IOFailure, CauseUnknown},
		{"unknown", usb.IOFailure, CauseUnknown},
		{"OK", usb.IOFailure, CauseUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			code, cause := TransferStatus(tt.status)
			if code != tt.code || cause != tt.cause {
				t.Fatalf("TransferStatus(%q) = (%v, %d), want (%v, %d)", tt.status, code, cause, tt.code, tt.cause)
			}
		})
	}
}

func TestDOMExceptionStatus(t *testing.T) {
	tests := []struct {
		name  string
		code  usb.Code
		cause int64
	}{
		{"NetworkError", usb.Disconnected, CauseNetworkError},
		{"NotFoundError", usb.Disconnected, CauseNotFoundError},
		{"SecurityError", usb.Unsupported, CauseSecurityError},
		{"InvalidStateError", usb.InvalidState, CauseInvalidStateError},
		{"AbortError", usb.Cancelled, CauseAbortError},
		{"NotSupportedError", usb.Unsupported, CauseNotSupportedError},
		{"DataError", usb.Malformed, CauseDataError},
		{"InvalidAccessError", usb.InvalidState, CauseInvalidAccessError},
		{"", usb.IOFailure, CauseUnknown},
		{"UnknownError", usb.IOFailure, CauseUnknown},
		{"networkerror", usb.IOFailure, CauseUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, cause := DOMExceptionStatus(tt.name)
			if code != tt.code || cause != tt.cause {
				t.Fatalf("DOMExceptionStatus(%q) = (%v, %d), want (%v, %d)", tt.name, code, cause, tt.code, tt.cause)
			}
		})
	}
}

func TestCauseCode(t *testing.T) {
	tests := []struct {
		cause int64
		code  usb.Code
	}{
		{CauseOK, usb.OK},
		{CauseStall, usb.Stall},
		{CauseBabble, usb.Malformed},
		{CauseNetworkError, usb.Disconnected},
		{CauseNotFoundError, usb.Disconnected},
		{CauseSecurityError, usb.Unsupported},
		{CauseInvalidStateError, usb.InvalidState},
		{CauseAbortError, usb.Cancelled},
		{CauseNotSupportedError, usb.Unsupported},
		{CauseDataError, usb.Malformed},
		{CauseInvalidAccessError, usb.InvalidState},
		{CauseUnknown, usb.IOFailure},
		{-1, usb.IOFailure},
		{CauseUnknown + 1, usb.IOFailure},
	}
	for _, tt := range tests {
		t.Run(usb.Code(tt.cause).Error(), func(t *testing.T) {
			if got := CauseCode(tt.cause); got != tt.code {
				t.Fatalf("CauseCode(%d) = %v, want %v", tt.cause, got, tt.code)
			}
		})
	}
}
