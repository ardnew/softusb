//go:build linux && (amd64 || arm64 || arm)

package functionfs

import (
	"encoding/binary"
	"syscall"
	"unsafe"
)

// Active FunctionFS reports POLLOUT only while SETUP is pending or cancelled.
// Native poll storage shares the owner's idle descriptor scratch, never Go
// stack.
func (s *Session) controlPending() (bool, error) {
	raw := s.queue.descriptor
	clear(raw)
	binary.LittleEndian.PutUint32(raw[:4], uint32(s.ep0))
	binary.LittleEndian.PutUint16(raw[4:6], syscall.EPOLLOUT)
	_, _, e := syscall.Syscall6(
		syscall.SYS_PPOLL,
		uintptr(unsafe.Pointer(&raw[0])),
		1,
		uintptr(unsafe.Pointer(s.queue.timeout)),
		0,
		0,
		0,
	)
	if e != 0 {
		return true, e
	}
	events := binary.LittleEndian.Uint16(raw[6:8])
	if events&(syscall.EPOLLERR|syscall.EPOLLHUP|0x20) != 0 {
		return true, syscall.EIO
	}
	return events&syscall.EPOLLOUT != 0, nil
}
