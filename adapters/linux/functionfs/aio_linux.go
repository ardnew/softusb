//go:build linux && (amd64 || arm64 || arm)

package functionfs

import (
	"errors"
	"math"
	"syscall"
	"unsafe"
)

// Fixed-width records from linux/aio_abi.h. Retained addresses refer to mmap
// storage.
type aioBlock struct {
	Data            uint64
	Key, RWFlags    uint32
	Opcode          uint16
	Priority        int16
	FD              uint32
	Buffer, Length  uint64
	Offset          int64
	Reserved        uint64
	Flags, ResultFD uint32
}
type aioEvent struct {
	Data, Object    uint64
	Result, Result2 int64
}

var (
	_ [64 - int(unsafe.Sizeof(aioBlock{}))]byte
	_ [int(unsafe.Sizeof(aioBlock{})) - 64]byte
	_ [32 - int(unsafe.Sizeof(aioEvent{}))]byte
	_ [int(unsafe.Sizeof(aioEvent{})) - 32]byte
)

type aioQueue struct {
	memory          []byte
	blocks          []aioBlock
	payload         []byte
	context         *uintptr
	vector          *uintptr
	event           *aioEvent
	timeout         *syscall.Timespec
	counter         []byte
	eventFD, waitFD int
	descriptor      []byte
	stride          int
	aioActive       bool
}

func newAIO(count, size int) (*aioQueue, error) {
	if count < 1 || count > 1024 || size < 1 || size > 1<<24 {
		return nil, syscall.EINVAL
	}
	stride := (size + 7) &^ 7
	total := uint64(count)*uint64(64+stride) + 88
	if total > min(uint64(math.MaxInt), math.MaxUint32) {
		return nil, syscall.EINVAL
	}
	memory, err := syscall.Mmap(
		-1,
		0,
		int(total),
		syscall.PROT_READ|syscall.PROT_WRITE,
		syscall.MAP_PRIVATE|syscall.MAP_ANON,
	)
	if err != nil {
		return nil, err
	}
	q := &aioQueue{memory: memory, stride: stride, eventFD: -1, waitFD: -1}
	q.blocks = unsafe.Slice((*aioBlock)(unsafe.Pointer(&memory[0])), count)
	q.payload = memory[count*64 : count*64+count*stride]
	tail := count*64 + count*stride
	q.context = (*uintptr)(unsafe.Pointer(&memory[tail]))
	q.vector = (*uintptr)(unsafe.Pointer(&memory[tail+8]))
	q.event = (*aioEvent)(unsafe.Pointer(&memory[tail+16]))
	q.timeout = (*syscall.Timespec)(unsafe.Pointer(&memory[tail+48]))
	q.counter = memory[tail+64 : tail+72]
	q.descriptor = memory[tail+72 : tail+81]
	_, _, e := syscall.Syscall(
		syscall.SYS_IO_SETUP,
		uintptr(count),
		uintptr(unsafe.Pointer(q.context)),
		0,
	)
	if e != 0 {
		cleanupErr := q.destroy()
		if cleanupErr != nil {
			if q.memory != nil {
				return q, errors.Join(e, cleanupErr)
			}
			return nil, errors.Join(e, cleanupErr)
		}
		return nil, e
	}
	q.aioActive = true
	fd, _, e := syscall.Syscall(
		syscall.SYS_EVENTFD2,
		0,
		syscall.O_NONBLOCK|syscall.O_CLOEXEC,
		0,
	)
	if e != 0 {
		cleanupErr := q.destroy()
		if cleanupErr != nil {
			if q.memory != nil {
				return q, errors.Join(e, cleanupErr)
			}
			return nil, errors.Join(e, cleanupErr)
		}
		return nil, e
	}
	q.eventFD = int(fd)

	q.waitFD, err = syscall.EpollCreate1(syscall.EPOLL_CLOEXEC)
	if err == nil {
		err = syscall.EpollCtl(
			q.waitFD,
			syscall.EPOLL_CTL_ADD,
			q.eventFD,
			&syscall.EpollEvent{Events: syscall.EPOLLIN, Fd: int32(q.eventFD)},
		)
	}
	if err != nil {
		cleanupErr := q.destroy()
		if cleanupErr != nil {
			if q.memory != nil {
				return q, errors.Join(err, cleanupErr)
			}
			return nil, errors.Join(err, cleanupErr)
		}
		return nil, err
	}
	return q, nil
}

func (q *aioQueue) buffer(slot int, length int) []byte {
	return q.payload[slot*q.stride : slot*q.stride+length]
}

func (q *aioQueue) submit(
	slot, fd int,
	read bool,
	length int,
	generation uint64,
) (bool, error) {
	b := &q.blocks[slot]
	*b = aioBlock{
		Data:     generation,
		FD:       uint32(fd),
		Buffer:   uint64(uintptr(unsafe.Pointer(&q.payload[slot*q.stride]))),
		Length:   uint64(length),
		Flags:    1,
		ResultFD: uint32(q.eventFD),
	}
	if !read {
		b.Opcode = 1
	}
	*q.vector = uintptr(unsafe.Pointer(b))
	n, _, e := syscall.Syscall(
		syscall.SYS_IO_SUBMIT,
		*q.context,
		1,
		uintptr(unsafe.Pointer(q.vector)),
	)
	if n == 1 {
		return true, nil
	}
	if e != 0 {
		return false, e
	}
	if n == 0 {
		return false, syscall.EAGAIN
	}
	return false, syscall.EIO
}

func (q *aioQueue) poll() (aioEvent, bool, error) {
	n, _, e := syscall.Syscall6(
		syscall.SYS_IO_GETEVENTS,
		*q.context,
		0,
		1,
		uintptr(unsafe.Pointer(q.event)),
		uintptr(unsafe.Pointer(q.timeout)),
		0,
	)
	if e != 0 {
		return aioEvent{}, false, e
	}
	if n == 0 {
		return aioEvent{}, false, nil
	}
	if n != 1 {
		return aioEvent{}, false, syscall.EIO
	}
	return *q.event, true, nil
}

func (q *aioQueue) cancel(slot int) (aioEvent, bool, error) {
	_, _, e := syscall.Syscall(
		syscall.SYS_IO_CANCEL,
		*q.context,
		uintptr(unsafe.Pointer(&q.blocks[slot])),
		uintptr(unsafe.Pointer(q.event)),
	)
	switch e {
	case 0:
		return *q.event, true, nil
	case syscall.EINVAL, syscall.EAGAIN, syscall.EINPROGRESS:
		return aioEvent{}, false, nil
	default:
		return aioEvent{}, false, e
	}
}

func (q *aioQueue) drainSignal() error {
	for {
		_, err := syscall.Read(q.eventFD, q.counter)
		if err == syscall.EAGAIN {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (q *aioQueue) wait() error {
	var events [1]syscall.EpollEvent
	_, err := waitEpoll(q.waitFD, events[:], -1)
	return err
}

// destroy is called only after all accepted records are terminal. io_destroy
// additionally waits for kernel context references before releasing its arena.
func (q *aioQueue) destroy() error {
	if q.memory == nil {
		return nil
	}
	if q.aioActive {
		_, _, e := syscall.Syscall(
			syscall.SYS_IO_DESTROY,
			*q.context,
			0,
			0,
		)
		if e != 0 {
			return e
		}
		q.aioActive = false
	}
	var errs error
	closeFD := func(fd *int) {
		if *fd >= 0 {
			if err := syscall.Close(*fd); err != nil {
				errs = errors.Join(errs, err)
			}
			*fd = -1
		}
	}
	closeFD(&q.eventFD)
	closeFD(&q.waitFD)
	if err := syscall.Munmap(q.memory); err != nil {
		return errors.Join(errs, err)
	}
	q.memory = nil
	q.blocks = nil
	q.payload = nil
	q.context = nil
	q.vector = nil
	q.event = nil
	q.timeout = nil
	q.counter = nil
	q.descriptor = nil
	return errs
}
