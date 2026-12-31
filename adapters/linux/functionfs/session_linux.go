//go:build linux && (amd64 || arm64 || arm)

// Package functionfs implements owner-driven Linux managed USB functions.
// Configfs deployment and UDC binding belong to the separate gadget package.
package functionfs

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/ardnew/softusb/usb"
)

const (
	functionFSMagic = 0xa647361
	interfaceRevmap = 0x6780
	endpointDesc    = 0x80096782
)

// Options reserves all transfer and control storage before registration.
// Open requires a fresh, caller-owned FunctionFS mount and exclusive lifecycle
// ownership.
type Options struct {
	Descriptors                           DescriptorSet
	Requests, TransferBytes, ControlBytes int
	Domain                                uint16
}
type EventKind uint8

const (
	Bind EventKind = iota
	Unbind
	Enable
	Disable
	Setup
	Suspend
	Resume
)

type Event struct {
	Kind  EventKind
	Setup usb.Setup
	Epoch uint64
}

// Endpoint maps a local generation-bound identity to the active native pipe.
// Descriptor.Address and NativeInterface are physical, not local identities.
type Endpoint struct {
	ID                         usb.EndpointID
	Interface, NativeInterface uint8
	Descriptor                 usb.EndpointDescriptor
}
type endpoint struct {
	info Endpoint
	fd   int
}
type request struct {
	active bool
	token  usb.Token
	buffer []byte
	read   bool
}

// Session and its Pool have one owner. They must not be copied or used
// concurrently.
type Session struct {
	image                                                        *Image
	ep0, epoll                                                   int
	queue                                                        *aioQueue
	endpoints                                                    []endpoint
	requests                                                     []request
	pool                                                         usb.Pool
	attachment                                                   usb.AttachmentID
	epoch                                                        uint64
	bound, enabled, suspended, pending, closing, closed, faulted bool
	serviced                                                     bool
	setup                                                        usb.Setup
	eventBytes                                                   [12]byte
	scratch                                                      []byte
	maxTransfer                                                  int
	lastError                                                    error
	read                                                         func(int, []byte) (int, error)
	write                                                        func(int, []byte) (int, error)
	ioctl                                                        func(int, uintptr, uintptr) (uintptr, syscall.Errno)
	probe                                                        func() (bool, error)

	openFailed bool
}

var nextSession atomic.Uint64

func nativeIoctl(fd int, op, arg uintptr) (uintptr, syscall.Errno) {
	r, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), op, arg)
	return r, e
}

// Open returns a nonnil Session with an error only when cleanup also failed;
// call Close on it to retry releasing resources it still owns.
func Open(path string, options Options) (session *Session, err error) {
	image, code := Compile(options.Descriptors)
	if code != usb.OK {
		return nil, code
	}
	if options.Requests < 1 || options.Requests > 1024 ||
		options.TransferBytes < 1 ||
		options.TransferBytes > 1<<24 ||
		options.ControlBytes < 0 ||
		options.ControlBytes > 65535 ||
		uint64(
			options.Requests,
		)*uint64(
			options.TransferBytes,
		) > uint64(
			^uint32(0),
		) {
		return nil, syscall.EINVAL
	}
	generation := nextSession.Load()
	for {
		if generation == ^uint64(0) {
			return nil, usb.Exhausted
		}
		if nextSession.CompareAndSwap(generation, generation+1) {
			generation++
			break
		}
		generation = nextSession.Load()
	}
	dir, err := syscall.Open(
		path,
		syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW,
		0,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := syscall.Close(dir); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	var fs syscall.Statfs_t
	if err = syscall.Fstatfs(dir, &fs); err != nil {
		return nil, err
	}
	if uint64(fs.Type) != functionFSMagic {
		return nil, fmt.Errorf("FunctionFS mount required: %w", syscall.ENODEV)
	}
	fd, err := syscall.Openat(
		dir,
		"ep0",
		syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC|syscall.O_NOFOLLOW,
		0,
	)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if closeErr := syscall.Close(fd); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
		return nil, err
	}
	s := &Session{
		image:       image,
		ep0:         fd,
		epoll:       -1,
		maxTransfer: options.TransferBytes,
		attachment: usb.AttachmentID{
			Domain:     options.Domain,
			Generation: generation,
		},
		scratch: make([]byte, options.ControlBytes),
		read:    syscall.Read,
		write:   syscall.Write,
		ioctl:   nativeIoctl,
	}
	s.probe = s.controlPending
	failed := true
	defer func() {
		if failed {
			if cleanupErr := s.releaseOpen(); cleanupErr != nil {
				err = errors.Join(err, cleanupErr)
			}
			if s.queue != nil {
				s.openFailed = true
				session = s
			}
		}
	}()
	s.epoll, err = syscall.EpollCreate1(syscall.EPOLL_CLOEXEC)
	if err != nil {
		return nil, err
	}
	if err = syscall.EpollCtl(
		s.epoll,
		syscall.EPOLL_CTL_ADD,
		fd,
		&syscall.EpollEvent{
			Events: syscall.EPOLLOUT | syscall.EPOLLIN,
			Fd:     int32(fd),
		},
	); err != nil {
		return nil, err
	}
	var readiness [1]syscall.EpollEvent
	n, err := syscall.EpollWait(s.epoll, readiness[:], 0)
	if err != nil {
		return nil, err
	}
	if n != 1 || readiness[0].Events&syscall.EPOLLOUT == 0 ||
		readiness[0].Events&syscall.EPOLLIN != 0 {
		return nil, fmt.Errorf(
			"fresh unregistered FunctionFS mount required: %w",
			usb.Busy,
		)
	}
	s.queue, err = newAIO(options.Requests, options.TransferBytes)
	if err != nil {
		return nil, err
	}
	if err = syscall.EpollCtl(
		s.epoll,
		syscall.EPOLL_CTL_ADD,
		s.queue.eventFD,
		&syscall.EpollEvent{
			Events: syscall.EPOLLIN,
			Fd:     int32(s.queue.eventFD),
		},
	); err != nil {
		return nil, err
	}
	s.requests = make([]request, options.Requests)
	code = s.pool.Init(
		make([]usb.RequestSlot, options.Requests),
		make([]usb.CompletionRecord, options.Requests),
		nil,
		uint32(options.Requests),
		uint32(options.Requests*options.TransferBytes),
	)
	if code != usb.OK {
		return nil, code
	}
	for _, blob := range [][]byte{image.DescriptorBytes, image.StringBytes} {
		n, err = s.write(fd, blob)
		if err != nil {
			return nil, err
		}
		if n != len(blob) {
			return nil, syscall.EIO
		}
	}
	if err = syscall.EpollCtl(
		s.epoll,
		syscall.EPOLL_CTL_MOD,
		fd,
		&syscall.EpollEvent{Events: syscall.EPOLLIN, Fd: int32(fd)},
	); err != nil {
		return nil, err
	}
	s.endpoints = make([]endpoint, len(image.Endpoints))
	for i := range s.endpoints {
		s.endpoints[i].fd = -1
	}
	for i, spec := range image.Endpoints {
		epfd, e := syscall.Openat(
			dir,
			"ep"+strconv.Itoa(i+1),
			syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC|syscall.O_NOFOLLOW,
			0,
		)
		if e != nil {
			return nil, e
		}
		s.endpoints[i] = endpoint{
			fd:   epfd,
			info: Endpoint{Interface: spec.Interface},
		}
	}
	failed = false
	return s, nil
}

func (s *Session) releaseOpen() error {
	var errs error
	if s.queue != nil {
		if err := s.queue.destroy(); err != nil {
			errs = errors.Join(errs, err)
		}
		if s.queue.memory == nil {
			s.queue = nil
		}
	}
	closeFD := func(fd *int) {
		if *fd >= 0 {
			n := *fd
			*fd = -1
			if err := syscall.Close(n); err != nil {
				errs = errors.Join(errs, err)
			}
		}
	}
	for i := range s.endpoints {
		closeFD(&s.endpoints[i].fd)
	}
	closeFD(&s.ep0)
	closeFD(&s.epoll)
	return errs
}
func (s *Session) Pool() *usb.Pool        { return &s.pool }
func (s *Session) LastNativeError() error { return s.lastError }
func (s *Session) Endpoints(dst []Endpoint) (int, usb.Code) {
	if !s.enabled || s.faulted || s.closing {
		return 0, usb.InvalidState
	}
	if len(dst) < len(s.endpoints) {
		return len(s.endpoints), usb.ShortBuffer
	}
	for i := range s.endpoints {
		dst[i] = s.endpoints[i].info
	}
	return len(s.endpoints), usb.OK
}

func (s *Session) NextEvent() (Event, error) {
	if s.closed {
		return Event{}, usb.InvalidState
	}
	if s.pending {
		return Event{}, usb.Busy
	}
	n, err := s.read(s.ep0, s.eventBytes[:])
	if err != nil {
		return Event{}, err
	}
	if n != 12 {
		return Event{}, s.fail(usb.AdapterFault)
	}
	event := Event{Kind: EventKind(s.eventBytes[8])}
	if event.Kind == Setup {
		event.Setup, _ = usb.DecodeSetup(s.eventBytes[:8])
		s.setup = event.Setup
		s.pending = true
		s.serviced = false
	}
	if err = s.applyEvent(event.Kind); err != nil {
		return event, err
	}
	event.Epoch = s.epoch
	return event, nil
}

func (s *Session) applyEvent(kind EventKind) error {
	switch kind {
	case Bind:
		s.bound = true
	case Unbind, Disable, Enable:
		s.enabled = false
		s.suspended = false
		if s.epoch == ^uint64(0) {
			return s.fail(usb.Exhausted)
		}
		s.epoch++
		if kind == Unbind {
			s.bound = false
		} else {
			s.bound = true
		}
		if err := s.drainRequests(); err != nil {
			return err
		}
		if kind == Enable {
			if err := s.refresh(); err != nil {
				if err == syscall.ENODEV || err == syscall.EAGAIN ||
					err == syscall.ESHUTDOWN {
					return nil
				}
				return s.fail(err)
			}
			s.enabled = true
		}
	case Suspend:
		s.suspended = true
	case Resume:
		s.suspended = false
	case Setup:
	default:
		return s.fail(usb.AdapterFault)
	}
	return nil
}

func (s *Session) refresh() error {
	var physical [256]uint8
	var found [256]bool
	count := 0
	for number := 0; number < 256 && count < s.image.Interfaces; number++ {
		local, e := s.ioctl(s.ep0, interfaceRevmap, uintptr(number))
		if e == syscall.EDOM {
			continue
		}
		if e != 0 {
			return e
		}
		if local >= uintptr(s.image.Interfaces) || found[local] {
			return usb.AdapterFault
		}
		physical[local] = uint8(number)
		found[local] = true
		count++
	}
	if count != s.image.Interfaces {
		return usb.AdapterFault
	}
	var seen [256]bool
	for i := range s.endpoints {
		raw := s.queue.descriptor
		clear(raw)
		_, e := s.ioctl(
			s.endpoints[i].fd,
			endpointDesc,
			uintptr(unsafe.Pointer(&raw[0])),
		)
		if e != 0 {
			return e
		}
		if (raw[0] != 7 && raw[0] != 9) || raw[1] != 5 {
			return usb.AdapterFault
		}
		actual := usb.EndpointDescriptor{
			Address:       usb.EndpointAddress(raw[2]),
			Attributes:    raw[3],
			MaxPacketSize: binary.LittleEndian.Uint16(raw[4:6]),
			Interval:      raw[6],
		}
		spec := s.image.Endpoints[i]
		if !actual.Address.Valid() || actual.Address.Number() == 0 ||
			seen[actual.Address] ||
			actual.Address.Direction() != spec.FullSpeed.Address.Direction() ||
			(!samePipe(actual, spec.FullSpeed) && !samePipe(actual, spec.HighSpeed)) {
			return usb.AdapterFault
		}
		seen[actual.Address] = true
		s.endpoints[i].info = Endpoint{
			ID: usb.EndpointID{
				Attachment: s.attachment,
				Epoch:      s.epoch,
				Address:    spec.FullSpeed.Address,
			},
			Interface:       spec.Interface,
			NativeInterface: physical[spec.Interface],
			Descriptor:      actual,
		}
	}
	return nil
}

func samePipe(a, b usb.EndpointDescriptor) bool {
	return b.Address.Number() != 0 && a.Attributes == b.Attributes &&
		a.MaxPacketSize == b.MaxPacketSize &&
		a.Interval == b.Interval
}

func (s *Session) fail(err error) error {
	s.faulted = true
	s.enabled = false
	s.pool.StopAccepting()
	s.lastError = err
	return err
}

// Wait waits for either a lifecycle/setup event or terminal endpoint I/O.
// It never consumes a SETUP packet or transfers ownership of a borrowed buffer.
// Runtime signal interruptions do not end the wait or extend its timeout.
func (s *Session) Wait(timeout time.Duration) error {
	if s.closed {
		return usb.InvalidState
	}
	if s.pending {
		return usb.Busy
	}
	var events [2]syscall.EpollEvent
	_, err := waitEpoll(s.epoll, events[:], timeout)
	return err
}

func waitEpoll(
	fd int,
	events []syscall.EpollEvent,
	timeout time.Duration,
) (int, error) {
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	for {
		milliseconds := -1
		if timeout >= 0 {
			remaining := timeout
			if timeout > 0 {
				remaining = max(time.Until(deadline), 0)
			}
			n := remaining / time.Millisecond
			if remaining%time.Millisecond != 0 {
				n++
			}
			if n > 1<<31-1 {
				n = 1<<31 - 1
			}
			milliseconds = int(n)
		}
		n, err := syscall.EpollWait(fd, events, milliseconds)
		if err != syscall.EINTR {
			return n, err
		}
	}
}

// Close requires an observed UNBIND. Call the deployment's Unbind first, then
// consume lifecycle events. Closing a bound FunctionFS instance can disconnect
// a composite gadget, so this API refuses that implicit operation.
func (s *Session) Close() error {
	if s.closed {
		return nil
	}
	if s.openFailed {
		err := s.releaseOpen()
		if s.queue == nil {
			s.closed = true
			s.openFailed = false
		}
		return err
	}
	if s.pending {
		return usb.Busy
	}
	// Observe already queued BIND/ENABLE events before deciding close is safe.
	for {
		_, err := s.NextEvent()
		if err == syscall.EAGAIN {
			break
		}
		if err != nil {
			return err
		}
		if s.pending {
			return usb.Busy
		}
	}
	if s.bound {
		return usb.Busy
	}
	s.closing = true
	s.enabled = false
	s.pool.StopAccepting()
	if err := s.drainRequests(); err != nil {
		return err
	}
	var first error
	if s.queue != nil {
		if err := s.queue.destroy(); err != nil {
			first = errors.Join(first, err)
		}
		if s.queue.memory != nil {
			return first
		}
		s.queue = nil
	}
	closeFD := func(fd *int) {
		if *fd >= 0 {
			n := *fd
			*fd = -1
			if err := syscall.Close(n); err != nil {
				first = errors.Join(first, err)
			}
		}
	}
	for i := range s.endpoints {
		closeFD(&s.endpoints[i].fd)
	}
	closeFD(&s.ep0)
	closeFD(&s.epoll)
	s.closed = true
	return first
}
