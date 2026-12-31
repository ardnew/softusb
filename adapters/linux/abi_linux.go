//go:build linux && (amd64 || arm64)

package linux

import (
	"syscall"
	"unsafe"
)

// These layouts are checked against linux/usbdevice_fs.h on both targets.
// Pointers in native records name mmap storage, never retained Go memory.
type nativeURB struct {
	Kind, Endpoint                         uint8
	_                                      [2]byte
	Status                                 int32
	Flags                                  uint32
	_                                      [4]byte
	Buffer                                 uintptr
	Length, Actual, Frame, Packets, Errors int32
	Signal                                 uint32
	Context                                uintptr
}
type nativePacket struct {
	Length, Actual uint32
	Status         int32
}
type (
	nativeAlternate struct{ Interface, Alternate uint32 }
	connectionInfo  struct {
		Size, Bus, Address, Speed uint32
		Ports                     uint8
		Path                      [7]uint8
	}
)

const (
	urbSize               = 56
	packetSize            = 12
	ioctlSetInterface     = 0x80085504
	ioctlSetConfiguration = 0x80045505
	ioctlSubmit           = 0x8038550a
	ioctlDiscard          = 0x550b
	ioctlReap             = 0x4008550d
	ioctlClaim            = 0x8004550f
	ioctlRelease          = 0x80045510
	ioctlClearHalt        = 0x80045515
	ioctlCapabilities     = 0x8004551a
	ioctlConnection       = 0x80185520
	ioctlForbidSuspend    = 0x5521
	ioctlAllowSuspend     = 0x5522
	ioctlWaitForResume    = 0x5523
	capReapDisconnected   = 0x10
	capConnectionInfo     = 0x80
	capSuspend            = 0x100
)

var (
	_ [urbSize - int(unsafe.Sizeof(nativeURB{}))]byte
	_ [int(unsafe.Sizeof(nativeURB{})) - urbSize]byte
)

type ioctlFunc func(int, uintptr, unsafe.Pointer) (uintptr, syscall.Errno)

func nativeIoctl(
	fd int,
	operation uintptr,
	arg unsafe.Pointer,
) (uintptr, syscall.Errno) {
	r, _, e := syscall.Syscall(
		syscall.SYS_IOCTL,
		uintptr(fd),
		operation,
		uintptr(arg),
	)
	return r, e
}
