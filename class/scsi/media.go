// Package scsi implements a bounded, direct-access SCSI block command profile.
package scsi

import (
	"errors"
	"io"
	"os"
)

const DefaultBlockSize uint32 = 512

var (
	ErrInvalidGeometry = errors.New("scsi: invalid media geometry")
	ErrOutOfRange      = errors.New("scsi: media access out of range")
	ErrReadOnly        = errors.New("scsi: media is read-only")
)

// Geometry describes fixed-size logical blocks. Blocks is nonzero and the
// byte capacity is Blocks*BlockSize.
type Geometry struct {
	BlockSize uint32
	Blocks    uint64
}

// Media is an explicitly bounded block backing store. Offsets passed to the
// byte-oriented methods are relative to the start of the medium. Writable is a
// capability: false is the safe default for media implementations.
type Media interface {
	Geometry() (Geometry, error)
	ReadAt(p []byte, offset uint64) (int, error)
	WriteAt(p []byte, offset uint64) (int, error)
	Sync() error
	Writable() bool
}

// MemoryMedia uses data in place; it does not copy or take ownership of the
// caller's slice. The read-only constructor is the default.
type MemoryMedia struct {
	data     []byte
	geometry Geometry
	writable bool
}

func NewMemoryMedia(data []byte, blockSize uint32) (*MemoryMedia, error) {
	return newMemoryMedia(data, blockSize, false)
}

// NewWritableMemoryMedia explicitly grants WRITE(10) capability to the device.
func NewWritableMemoryMedia(
	data []byte,
	blockSize uint32,
) (*MemoryMedia, error) {
	return newMemoryMedia(data, blockSize, true)
}

func newMemoryMedia(
	data []byte,
	blockSize uint32,
	writable bool,
) (*MemoryMedia, error) {
	g, err := geometryForBytes(uint64(len(data)), blockSize)
	if err != nil {
		return nil, err
	}
	return &MemoryMedia{data: data, geometry: g, writable: writable}, nil
}

func (m *MemoryMedia) Geometry() (Geometry, error) {
	if m == nil {
		return Geometry{}, ErrInvalidGeometry
	}
	return m.geometry, nil
}

func (m *MemoryMedia) Writable() bool { return m != nil && m.writable }

func (m *MemoryMedia) ReadAt(p []byte, offset uint64) (int, error) {
	if m == nil {
		return 0, ErrInvalidGeometry
	}
	if len(p) == 0 {
		return 0, nil
	}
	capacity := uint64(len(m.data))
	if offset > capacity {
		return 0, ErrOutOfRange
	}
	if offset == capacity {
		return 0, io.EOF
	}
	n := len(p)
	if available := capacity - offset; uint64(n) > available {
		n = int(available)
	}
	start := int(offset)
	copied := copy(p[:n], m.data[start:start+n])
	if copied != len(p) {
		return copied, io.EOF
	}
	return copied, nil
}

func (m *MemoryMedia) WriteAt(p []byte, offset uint64) (int, error) {
	if m == nil {
		return 0, ErrInvalidGeometry
	}
	if !m.writable {
		return 0, ErrReadOnly
	}
	if len(p) == 0 {
		return 0, nil
	}
	capacity := uint64(len(m.data))
	if offset > capacity {
		return 0, ErrOutOfRange
	}
	if offset == capacity {
		return 0, ErrOutOfRange
	}
	n := len(p)
	if available := capacity - offset; uint64(n) > available {
		n = int(available)
	}
	start := int(offset)
	copied := copy(m.data[start:start+n], p[:n])
	if copied != len(p) {
		return copied, io.ErrShortWrite
	}
	return copied, nil
}

func (m *MemoryMedia) Sync() error { return nil }

// FileMedia owns an existing file opened read-only or, when explicitly
// requested, read/write. It snapshots the file's byte length at open time and
// never creates, truncates, or extends the file.
type FileMedia struct {
	file     *os.File
	geometry Geometry
	size     uint64
	writable bool
}

func OpenFileMedia(path string, blockSize uint32) (*FileMedia, error) {
	return openFileMedia(path, blockSize, false)
}

// OpenWritableFileMedia explicitly opens an existing file with write access.
func OpenWritableFileMedia(path string, blockSize uint32) (*FileMedia, error) {
	return openFileMedia(path, blockSize, true)
}

func openFileMedia(
	path string,
	blockSize uint32,
	writable bool,
) (*FileMedia, error) {
	flags := os.O_RDONLY
	if writable {
		flags = os.O_RDWR
	}
	f, err := os.OpenFile(path, flags, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if info.Size() < 0 {
		_ = f.Close()
		return nil, ErrInvalidGeometry
	}
	g, err := geometryForBytes(uint64(info.Size()), blockSize)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return &FileMedia{
		file:     f,
		geometry: g,
		size:     uint64(info.Size()),
		writable: writable,
	}, nil
}

func (m *FileMedia) Geometry() (Geometry, error) {
	if m == nil || m.file == nil {
		return Geometry{}, ErrInvalidGeometry
	}
	return m.geometry, nil
}

func (m *FileMedia) Writable() bool { return m != nil && m.writable }

func (m *FileMedia) ReadAt(p []byte, offset uint64) (int, error) {
	if m == nil || m.file == nil {
		return 0, os.ErrClosed
	}
	if len(p) == 0 {
		return 0, nil
	}
	if offset > m.size {
		return 0, ErrOutOfRange
	}
	if offset == m.size {
		return 0, io.EOF
	}
	n := len(p)
	if available := m.size - offset; uint64(n) > available {
		n = int(available)
	}
	read, err := m.file.ReadAt(p[:n], int64(offset))
	if err != nil {
		return read, err
	}
	if read != len(p) {
		return read, io.EOF
	}
	return read, nil
}

func (m *FileMedia) WriteAt(p []byte, offset uint64) (int, error) {
	if m == nil || m.file == nil {
		return 0, os.ErrClosed
	}
	if !m.writable {
		return 0, ErrReadOnly
	}
	if len(p) == 0 {
		return 0, nil
	}
	if offset > m.size || offset == m.size {
		return 0, ErrOutOfRange
	}
	n := len(p)
	if available := m.size - offset; uint64(n) > available {
		n = int(available)
	}
	written, err := m.file.WriteAt(p[:n], int64(offset))
	if err != nil {
		return written, err
	}
	if written != len(p) {
		return written, io.ErrShortWrite
	}
	return written, nil
}

func (m *FileMedia) Sync() error {
	if m == nil || m.file == nil {
		return os.ErrClosed
	}
	if !m.writable {
		return nil
	}
	return m.file.Sync()
}

func (m *FileMedia) Close() error {
	if m == nil || m.file == nil {
		return nil
	}
	return m.file.Close()
}

func geometryForBytes(size uint64, blockSize uint32) (Geometry, error) {
	if blockSize == 0 || size == 0 || size%uint64(blockSize) != 0 {
		return Geometry{}, ErrInvalidGeometry
	}
	blocks := size / uint64(blockSize)
	if blocks == 0 {
		return Geometry{}, ErrInvalidGeometry
	}
	return Geometry{BlockSize: blockSize, Blocks: blocks}, nil
}
