//go:build linux && (amd64 || arm64)

package linux

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"github.com/ardnew/softusb/host"
	"github.com/ardnew/softusb/usb"
)

// Host owns attachment generations across session closure and reconnect.
// All Host and Session methods, including Pool reads, have one logical owner.
// Do not copy an initialized Host or Session.
type Host struct{ state host.State }

func NewHost(devices int) (*Host, error) {
	if devices < 1 || devices > 128 {
		return nil, usb.Malformed
	}
	h := new(Host)
	if c := h.state.Init(
		make([]host.AttachmentRecord, devices),
		make([]host.InterfaceRecord, devices*64),
		make([]host.EndpointRecord, devices*30),
	); c != usb.OK {
		return nil, c
	}
	return h, nil
}

// Limits bound all per-session request, result, packet, and native storage.
// TransferBytes excludes the eight-byte control SETUP prefix.
// IsoPackets may be zero. Linux usbfs accepts at most 128 packets per URB.
type (
	Limits           struct{ Requests, TransferBytes, IsoPackets int }
	claimedInterface struct {
		used      bool
		claim     host.Claim
		alternate uint8
	}
)

type endpoint struct {
	id         usb.EndpointID
	claim      host.Claim
	descriptor usb.EndpointDescriptor
	number     uint8
}
type nativeRequest struct {
	token           usb.Token
	buffer          []byte
	endpoint        usb.EndpointID
	pending         bool
	control         bool
	direction       usb.Direction
	number          int16
	offset, packets int
}

// Session holds one confirmed usbfs file description and bounded native arena.
// Opening does not claim an interface or change configuration or alternate.
// The kernel acquires an active runtime-PM vote for this usbfs file
// description.
// Runtime is for bulk/interrupt submission; SubmitIso takes packet lengths.
// Do not replace its fields or submit directly through its Driver.
type Session struct {
	Runtime                                 host.Runtime
	host                                    *Host
	pool                                    usb.Pool
	info                                    DeviceInfo
	attachment                              usb.AttachmentID
	configuration                           usb.ConfigView
	configurations                          []usb.ConfigView
	fd, epoll                               int
	arena                                   []byte
	stride, payloadOffset                   int
	limits                                  Limits
	requests                                []nativeRequest
	packetResults                           []usb.PacketResult
	claims                                  [64]claimedInterface
	endpoints                               [32]endpoint
	isoLengths                              []uint32
	pending                                 int
	capabilities                            uint32
	closing, closed, disconnected, detached bool
	last                                    syscall.Errno
	ioctl                                   ioctlFunc
}

// Open checks the sysfs generation, node identity, native connection,
// descriptors,
// and active configuration. No interface is acquired implicitly.
func (h *Host) Open(info DeviceInfo, limits Limits) (_ *Session, err error) {
	if h == nil || limits.Requests < 1 || limits.TransferBytes < 1 ||
		limits.TransferBytes > 0x7fffffff-8 ||
		limits.IsoPackets < 0 ||
		limits.IsoPackets > 128 ||
		uint64(limits.Requests)*uint64(limits.TransferBytes) > 0xffffffff ||
		uint64(limits.Requests) > 0xffffffff {
		return nil, usb.Malformed
	}
	current, err := inspectDevice(info.SystemPath)
	if err != nil {
		return nil, err
	}
	if current != info {
		return nil, usb.Stale
	}
	if info.Speed == 0 {
		return nil, usb.Unsupported
	}
	fd, err := syscall.Open(info.Node(), syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	s := &Session{
		host:   h,
		info:   info,
		fd:     fd,
		epoll:  -1,
		limits: limits,
		ioctl:  nativeIoctl,
	}
	defer func() {
		if err == nil {
			return
		}
		if s.epoll >= 0 {
			if closeErr := syscall.Close(s.epoll); closeErr != nil {
				err = errors.Join(err, closeErr)
			}
		}
		if s.arena != nil {
			if unmapErr := syscall.Munmap(s.arena); unmapErr != nil {
				err = errors.Join(err, unmapErr)
			}
		}
		if closeErr := syscall.Close(fd); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	var stat syscall.Stat_t
	if err = syscall.Fstat(fd, &stat); err != nil {
		return nil, err
	}
	minor := (stat.Rdev & 0xff) | ((stat.Rdev >> 12) & 0xffffff00)
	major := ((stat.Rdev >> 8) & 0xfff) | ((stat.Rdev >> 32) & 0xfffff000)
	if stat.Mode&syscall.S_IFMT != syscall.S_IFCHR || major != 189 ||
		minor != uint64(info.Bus-1)*128+uint64(info.Address-1) {
		return nil, usb.Stale
	}
	var caps uint32
	if _, e := s.ioctl(fd, ioctlCapabilities, unsafe.Pointer(&caps)); e != 0 {
		return nil, e
	}
	if caps&(capReapDisconnected|capConnectionInfo) != (capReapDisconnected | capConnectionInfo) {
		return nil, usb.Unsupported
	}
	s.capabilities = caps
	conn := connectionInfo{Size: 24}
	if _, e := s.ioctl(fd, ioctlConnection, unsafe.Pointer(&conn)); e != 0 {
		return nil, e
	}
	expectedSpeed := uint32(
		info.Speed,
	) // Kernel USB_SPEED_LOW/FULL/HIGH are 1/2/3.
	if conn.Size < 24 || conn.Bus != uint32(info.Bus) ||
		conn.Address != uint32(info.Address) ||
		conn.Speed != expectedSpeed {
		return nil, usb.Stale
	}
	current, err = inspectDevice(info.SystemPath)
	if err != nil {
		return nil, err
	}
	if current != info {
		return nil, usb.Stale
	}
	rawFile, err := os.Open(filepath.Join(info.SystemPath, "descriptors"))
	if err != nil {
		return nil, err
	}
	raw, readErr := io.ReadAll(io.LimitReader(rawFile, (1<<24)+1))
	closeErr := rawFile.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if len(raw) > 1<<24 {
		return nil, usb.Malformed
	}
	s.configurations, err = parseConfigurations(raw, info.Speed)
	if err != nil {
		return nil, err
	}
	s.payloadOffset = (urbSize + packetSize*limits.IsoPackets + 7) &^ 7
	s.stride = (s.payloadOffset + 8 + limits.TransferBytes + 63) &^ 63
	total := uint64(
		s.stride,
	)*uint64(
		limits.Requests,
	) + 8 // Native REAPURB output cell.
	if total > uint64(int(^uint(0)>>1)) {
		return nil, usb.Exhausted
	}
	s.arena, err = syscall.Mmap(
		-1,
		0,
		int(total),
		syscall.PROT_READ|syscall.PROT_WRITE,
		syscall.MAP_PRIVATE|syscall.MAP_ANON,
	)
	if err != nil {
		return nil, err
	}
	s.requests = make([]nativeRequest, limits.Requests)
	s.packetResults = make([]usb.PacketResult, limits.IsoPackets)
	if c := s.pool.Init(
		make([]usb.RequestSlot, limits.Requests),
		make([]usb.CompletionRecord, limits.Requests),
		make([]usb.PacketResult, limits.Requests*limits.IsoPackets),
		uint32(limits.Requests),
		uint32(uint64(limits.Requests)*uint64(limits.TransferBytes)),
	); c != usb.OK {
		return nil, c
	}
	value, err := currentConfiguration(s.info)
	if err != nil {
		return nil, err
	}
	if value != 0 {
		s.configuration, err = s.findConfiguration(value)
		if err != nil {
			return nil, err
		}
	}
	s.epoll, err = syscall.EpollCreate1(syscall.EPOLL_CLOEXEC)
	if err != nil {
		return nil, err
	}
	if err = syscall.EpollCtl(
		s.epoll,
		syscall.EPOLL_CTL_ADD,
		fd,
		&syscall.EpollEvent{
			Events: syscall.EPOLLOUT | syscall.EPOLLERR | syscall.EPOLLHUP,
			Fd:     int32(fd),
		},
	); err != nil {
		return nil, err
	}
	var c usb.Code
	s.attachment, c = h.state.Attach(info.Bus, info.Address, info.Speed)
	if c != usb.OK {
		return nil, c
	}
	if c = h.state.ObserveConfiguration(
		s.attachment,
		s.configuration.Value(),
	); c != usb.OK {
		if detachCode := h.state.Detach(s.attachment); detachCode != usb.OK {
			return nil, errors.Join(c, detachCode)
		}
		return nil, c
	}
	s.Runtime = host.Runtime{State: &h.state, Pool: &s.pool, Driver: s}
	return s, nil
}

func parseConfigurations(
	raw []byte,
	speed usb.Speed,
) ([]usb.ConfigView, error) {
	d, c := usb.DecodeDeviceDescriptor(raw)
	if c != usb.OK {
		return nil, c
	}
	if c = usb.ValidateDeviceDescriptor(d, speed); c != usb.OK {
		return nil, c
	}
	if len(raw) < int(raw[0]) {
		return nil, usb.ShortBuffer
	}
	views := make([]usb.ConfigView, 0, int(d.NumConfigurations))
	for pos := int(raw[0]); pos < len(raw); {
		desc, c := usb.DecodeConfigDescriptor(raw[pos:])
		if c != usb.OK {
			return nil, c
		}
		end := pos + int(desc.TotalLength)
		if end > len(raw) {
			return nil, usb.ShortBuffer
		}
		view, c := usb.ParseConfig(raw[pos:end], speed)
		if c != usb.OK {
			return nil, c
		}
		for _, old := range views {
			if old.Value() == view.Value() {
				return nil, usb.Malformed
			}
		}
		views = append(views, view)
		pos = end
	}
	if len(views) != int(d.NumConfigurations) {
		return nil, usb.Malformed
	}
	return views, nil
}

func (s *Session) findConfiguration(value uint8) (usb.ConfigView, error) {
	if value == 0 {
		return usb.ConfigView{}, nil
	}
	for _, view := range s.configurations {
		if view.Value() == value {
			return view, nil
		}
	}
	return usb.ConfigView{}, usb.Malformed
}
func (s *Session) Info() DeviceInfo              { return s.info }
func (s *Session) Attachment() usb.AttachmentID  { return s.attachment }
func (s *Session) Configuration() usb.ConfigView { return s.configuration }

// Pool exposes leased terminal results. Keep one owner; do not reinitialize it.
func (s *Session) Pool() *usb.Pool { return &s.pool }

// LastNativeError preserves errno for a rejected asynchronous native operation.
func (s *Session) LastNativeError() syscall.Errno { return s.last }

func (s *Session) usable() error {
	if s.closed || s.closing {
		return usb.InvalidState
	}
	if s.disconnected {
		return usb.Disconnected
	}
	return nil
}

func (s *Session) ClaimInterface(number uint8) (host.Claim, error) {
	if err := s.usable(); err != nil {
		return host.Claim{}, err
	}
	if number >= 64 {
		return host.Claim{}, usb.Unsupported
	}
	if s.claims[number].used || s.controlPending() {
		return host.Claim{}, usb.Busy
	}
	value, err := currentConfiguration(s.info)
	if err != nil {
		return host.Claim{}, err
	}
	if value != s.configuration.Value() {
		return host.Claim{}, usb.Stale
	}
	var found bool
	for n := uint16(0); ; n++ {
		desc, ok := s.configuration.InterfaceAt(n)
		if !ok {
			break
		}
		if desc.Number == number {
			found = true
			break
		}
	}
	if !found {
		return host.Claim{}, usb.Malformed
	}
	nr := uint32(number)
	if _, e := s.ioctl(s.fd, ioctlClaim, unsafe.Pointer(&nr)); e != 0 {
		s.last = e
		return host.Claim{}, e
	}
	alternate, err := currentAlternate(s.info, s.configuration.Value(), number)
	if err != nil {
		_, e := s.ioctl(s.fd, ioctlRelease, unsafe.Pointer(&nr))
		if e != 0 {
			s.closing = true
			return host.Claim{}, e
		}
		return host.Claim{}, err
	}
	claim, c := s.host.state.ObserveClaim(
		s.attachment,
		s.configuration,
		number,
		alternate,
	)
	if c != usb.OK {
		if _, e := s.ioctl(s.fd, ioctlRelease, unsafe.Pointer(&nr)); e != 0 {
			s.closing = true
			return host.Claim{}, e
		}
		return host.Claim{}, c
	}
	s.claims[number] = claimedInterface{true, claim, alternate}
	return claim, nil
}

func (s *Session) claimNumber(claim host.Claim) (uint8, error) {
	for n := range s.claims {
		if s.claims[n].used && s.claims[n].claim == claim {
			return uint8(n), nil
		}
	}
	return 0, usb.Stale
}

func (s *Session) interfacePending(number uint8) bool {
	for n := range s.requests {
		r := &s.requests[n]
		if r.pending && (r.control || r.number == int16(number)) {
			return true
		}
	}
	return false
}

func (s *Session) controlPending() bool {
	for n := range s.requests {
		if s.requests[n].pending && s.requests[n].control {
			return true
		}
	}
	return false
}

func (s *Session) invalidateEndpoints(number uint8) {
	for n := range s.endpoints {
		if s.endpoints[n].id.Valid() && s.endpoints[n].number == number {
			s.endpoints[n] = endpoint{}
		}
	}
}

func (s *Session) ReleaseInterface(claim host.Claim) error {
	if err := s.usable(); err != nil {
		return err
	}
	number, err := s.claimNumber(claim)
	if err != nil {
		return err
	}
	if s.interfacePending(number) {
		return usb.Busy
	}
	nr := uint32(number)
	if _, e := s.ioctl(s.fd, ioctlRelease, unsafe.Pointer(&nr)); e != 0 {
		s.last = e
		return e
	}
	if c := s.host.state.ReleaseClaim(claim); c != usb.OK {
		return c
	}
	s.claims[number] = claimedInterface{}
	s.invalidateEndpoints(number)
	return nil
}

// SetAlternate affects only the explicitly claimed interface. Drain its work
// first.
func (s *Session) SetAlternate(
	claim host.Claim,
	alternate uint8,
) (host.Claim, error) {
	if err := s.usable(); err != nil {
		return host.Claim{}, err
	}
	number, err := s.claimNumber(claim)
	if err != nil {
		return host.Claim{}, err
	}
	if s.interfacePending(number) {
		return host.Claim{}, usb.Busy
	}
	if _, ok := s.configuration.Interface(number, alternate); !ok {
		return host.Claim{}, usb.Malformed
	}
	setting := nativeAlternate{uint32(number), uint32(alternate)}
	if _, e := s.ioctl(
		s.fd,
		ioctlSetInterface,
		unsafe.Pointer(&setting),
	); e != 0 {
		s.last = e
		return host.Claim{}, e
	}
	updated, c := s.host.state.ObserveAlternate(
		claim,
		s.configuration,
		alternate,
	)
	if c != usb.OK {
		s.closing = true
		return host.Claim{}, c
	}
	s.claims[number] = claimedInterface{true, updated, alternate}
	s.invalidateEndpoints(number)
	return updated, nil
}

// SetConfiguration is explicit and requires all local interfaces and requests
// released.
// The kernel can reject it when an unrelated driver owns any interface.
func (s *Session) SetConfiguration(value uint8) error {
	if err := s.usable(); err != nil {
		return err
	}
	if s.pending != 0 {
		return usb.Busy
	}
	for n := range s.claims {
		if s.claims[n].used {
			return usb.Busy
		}
	}
	view, err := s.findConfiguration(value)
	if err != nil {
		return err
	}
	nr := uint32(value)
	if _, e := s.ioctl(
		s.fd,
		ioctlSetConfiguration,
		unsafe.Pointer(&nr),
	); e != 0 {
		s.last = e
		return e
	}
	if c := s.host.state.ObserveConfiguration(
		s.attachment,
		value,
	); c != usb.OK {
		s.closing = true
		return c
	}
	s.configuration = view
	return nil
}

func endpointIndex(
	address usb.EndpointAddress,
) int {
	return int(address&15) | int(address&0x80)>>3
}

func (s *Session) Bind(
	claim host.Claim,
	address usb.EndpointAddress,
) (usb.EndpointID, error) {
	if err := s.usable(); err != nil {
		return usb.EndpointID{}, err
	}
	number, err := s.claimNumber(claim)
	if err != nil {
		return usb.EndpointID{}, err
	}
	id, c := s.host.state.Bind(claim, s.configuration, address)
	if c != usb.OK {
		return usb.EndpointID{}, c
	}
	desc, c := s.host.state.EndpointDescriptor(id)
	if c != usb.OK {
		return usb.EndpointID{}, c
	}
	s.endpoints[endpointIndex(address)] = endpoint{id, claim, desc, number}
	return id, nil
}

// ClearHalt uses the native toggle-reset operation, not a raw EP0 request.
func (s *Session) ClearHalt(id usb.EndpointID) error {
	if err := s.usable(); err != nil {
		return err
	}
	ep, c := s.endpoint(id)
	if c != usb.OK {
		return c
	}
	if ep.descriptor.TransferType() == usb.Isochronous {
		return usb.Unsupported
	}
	if s.interfacePending(ep.number) {
		return usb.Busy
	}
	address := uint32(id.Address)
	_, e := s.ioctl(s.fd, ioctlClearHalt, unsafe.Pointer(&address))
	s.last = e
	if e != 0 {
		return e
	}
	return nil
}
