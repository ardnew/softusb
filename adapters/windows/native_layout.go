//go:build windows && (amd64 || arm64)

package windows

import "unsafe"

// These layouts match the fixed native records in setupapi.h, winusb.h, usb.h,
// and usbdlib.h. All selected targets use 64-bit pointers. Variable descriptor
// tails are addressed by offset.
type spDeviceInterfaceData struct {
	CBSize    uint32
	ClassGUID GUID
	Flags     uint32
	Reserved  uintptr
}

type spDevInfoData struct {
	CBSize    uint32
	ClassGUID GUID
	DevInst   uint32
	Reserved  uintptr
}

type winOverlapped struct {
	Internal     uintptr
	InternalHigh uintptr
	Offset       uint32
	OffsetHigh   uint32
	Event        uintptr
}

type winUSBInterfaceDescriptor struct {
	Length, DescriptorType                          byte
	InterfaceNumber, AlternateSetting, NumEndpoints byte
	Class, Subclass, Protocol, StringIndex          byte
}

type devPropKey struct {
	Format GUID
	PID    uint32
}

type winUSBPipeInfo struct {
	PipeType          uint32
	PipeID            uint8
	MaximumPacketSize uint16
	Interval          uint8
}

type winUSBPipeInfoEx struct {
	PipeType                uint32
	PipeID                  uint8
	MaximumPacketSize       uint16
	Interval                uint8
	MaximumBytesPerInterval uint32
}

var (
	_ [32 - unsafe.Sizeof(spDeviceInterfaceData{})]byte
	_ [unsafe.Sizeof(spDeviceInterfaceData{}) - 32]byte
	_ [32 - unsafe.Sizeof(spDevInfoData{})]byte
	_ [unsafe.Sizeof(spDevInfoData{}) - 32]byte
	_ [32 - unsafe.Sizeof(winOverlapped{})]byte
	_ [unsafe.Sizeof(winOverlapped{}) - 32]byte
	_ [12 - unsafe.Sizeof(winUSBPipeInfo{})]byte
	_ [unsafe.Sizeof(winUSBPipeInfo{}) - 12]byte
	_ [16 - unsafe.Sizeof(winUSBPipeInfoEx{})]byte
	_ [unsafe.Sizeof(winUSBPipeInfoEx{}) - 16]byte
	_ [12 - unsafe.Sizeof(usbdIsoPacketDescriptor{})]byte
	_ [unsafe.Sizeof(usbdIsoPacketDescriptor{}) - 12]byte
)
