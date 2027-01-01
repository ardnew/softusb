// Package webusb implements a managed USB host adapter targeting WebAssembly
// (GOOS=js GOARCH=wasm) using the browser WebUSB API (navigator.usb).
//
// The caller owns each Host and Session from one goroutine. JavaScript Promise
// completion callbacks never block and never mutate usb.Pool directly; they
// enqueue bounded completion records into an internal EventQueue. Call Drain or
// Wait on the owner goroutine to record and retire results in the Pool.
//
// WebUSB does not support per-transfer cancellation. Driver.Cancel always
// returns usb.Unsupported without fabricating a terminal completion.
package webusb

import "fmt"

// DeviceID identifies one observed WebUSB USBDevice object within a Host.
// It is not a persistent hardware identifier or USB bus address.
type DeviceID uint64

// DeviceFilter matches USB devices in Host.RequestDevice. Only fields whose
// corresponding Has* flag is true (or non-empty SerialNumber) are sent to
// navigator.usb.requestDevice.
type DeviceFilter struct {
	VendorID        uint16
	HasVendorID     bool
	ProductID       uint16
	HasProductID    bool
	ClassCode       uint8
	HasClassCode    bool
	SubclassCode    uint8
	HasSubclassCode bool
	ProtocolCode    uint8
	HasProtocolCode bool
	SerialNumber    string
}

// DeviceInfo is a read-only discovery handle returned by Host.Discover and
// Host.RequestDevice.
type DeviceInfo struct {
	ID DeviceID
}

// DeviceSummary is a read-only snapshot of metadata exposed directly by a
// browser USBDevice object.
type DeviceSummary struct {
	ID                 DeviceID
	VendorID           uint16
	ProductID          uint16
	USBVersionMajor    uint8
	USBVersionMinor    uint8
	USBVersionSubminor uint8
	DeviceClass        uint8
	DeviceSubclass     uint8
	DeviceProtocol     uint8
	Manufacturer       string
	Product            string
	Serial             string
	Opened             bool
	ConfigurationValue uint8
}

// Options fixes Host state capacity for its entire lifetime. State is never
// recreated when a device session closes, so attachment generations keep moving
// forward after reconnects.
type Options struct {
	AttachmentCapacity int
	InterfaceCapacity  int
	EndpointCapacity   int
}

// SessionOptions fixes bounded transfer and callback capacity at Session open.
// MaxTransfers sets both the usb.Pool transfer slot capacity and the number of
// pre-allocated Promise callback pairs. MaxIsoPackets sets the maximum number
// of isochronous packets per transfer (zero disables isochronous requests).
type SessionOptions struct {
	MaxTransfers  int
	MaxIsoPackets int
}

// NativeError preserves a WebUSB / DOMException failure for operations that
// reject before native acceptance. Accepted-request causes are stored in
// usb.Result.Cause.
type NativeError struct {
	Operation string
	Name      string
	Message   string
	Cause     int64
}

func (e NativeError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("webusb: %s failed (%s: %s)", e.Operation, e.Name, e.Message)
	}
	if e.Name != "" {
		return fmt.Sprintf("webusb: %s failed (%s)", e.Operation, e.Name)
	}
	return fmt.Sprintf("webusb: %s failed (cause %d)", e.Operation, e.Cause)
}
