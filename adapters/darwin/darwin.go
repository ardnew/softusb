//go:build darwin && cgo

// Package darwin implements a managed USB host adapter with IOUSBHost.
//
// The caller owns each Host and Session from one goroutine. Native completion
// callbacks only enqueue bounded integer records. Call Drain on that owner to
// record and retire results in the Pool.
package darwin

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Foundation -framework IOKit -framework IOUSBHost
#include "bridge.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ardnew/softusb/adapters/darwin/internal"
	"github.com/ardnew/softusb/host"
	"github.com/ardnew/softusb/usb"
)

// DeviceID is an IOKit registry entry ID. It identifies one observed service,
// not a persistent device identity or USB address.
type DeviceID uint64

// DeviceInfo is a read-only discovery result. Open resolves ID again and fails
// if that exact IOKit service has gone away.
type DeviceInfo struct{ ID DeviceID }

// DeviceSummary is a read-only IOKit registry snapshot of one USB device.
type DeviceSummary struct {
	ID           DeviceID
	LocationID   uint32
	VendorID     uint16
	ProductID    uint16
	Address      uint8
	DeviceClass  uint8
	Device       usb.DeviceDescriptor
	Manufacturer string
	Product      string
	Serial       string
	Speed        usb.Speed
	NativeSpeed  uint8
}

// Options fixes Host state capacity for its entire lifetime. State is never
// recreated when a device session closes, so attachment generations keep moving
// forward after reconnects.
type Options struct {
	AttachmentCapacity int
	InterfaceCapacity  int
	EndpointCapacity   int
}

// SessionOptions fixes all native transfer storage at open. Each element of
// NativeBufferLengths creates one request object with exactly that IOUSBHost
// ioData length. Repeat a length to allow concurrent requests of that size.
// A transfer with another length is rejected; kernel-backed ioData length and
// capacity are never changed. MaxIsoPackets sets each request's fixed frame
// list capacity. Zero disables isochronous requests.
type SessionOptions struct {
	NativeBufferLengths []int
	MaxIsoPackets       int
	TransferTimeout     time.Duration
}

// CancelScope reports the native effect of cancellation. IOUSBHost aborts all
// pending operations on the selected pipe, not only the named request.
type CancelScope uint8

const (
	CancelScopeNone CancelScope = iota
	CancelScopePipe
	CancelScopeControlEndpoint
)

// NativeError preserves an IOReturn value for operations that reject before
// native acceptance. Accepted-request causes are stored in [usb.Result.Cause].
type NativeError struct {
	Operation string
	Cause     int64
}

func (e NativeError) Error() string {
	return fmt.Sprintf(
		"darwin: %s failed (IOReturn %#x)",
		e.Operation,
		uint32(e.Cause),
	)
}

// Host owns persistent generation-checked host state. All methods are single-
// owner and are not safe for concurrent use.
type Host struct {
	state      host.State
	options    Options
	sessions   map[DeviceID]*Session
	domainNext uint32
	closed     bool
}

// Session owns one native device session, one bounded Pool, and its stable
// Objective-C request/data/frame objects. Completion results remain readable
// after Close until the caller takes or releases them from Runtime().Pool.
type Session struct {
	owner                          *Host
	id                             DeviceID
	attachment                     usb.AttachmentID
	native                         *C.SoftUSBSession
	pool                           usb.Pool
	runtime                        host.Runtime
	events                         *internal.EventQueue
	callbackID                     uint64
	config                         []byte
	configView                     usb.ConfigView
	configValue                    uint8
	speed                          usb.Speed
	options                        SessionOptions
	requests                       []*C.SoftUSBRequest
	requestLen                     []int
	nativeBusy                     []bool
	requestMap                     []requestState
	packetLens                     []uint32
	packetTemp                     []usb.PacketResult
	interfaces                     []interfaceSlot
	endpoints                      []endpointSlot
	active                         int
	closing                        bool
	closed                         bool
	removed, detached              bool
	faulted                        atomic.Bool
	lastCause                      int64
	hasCause                       bool
	nativeCause                    C.int64_t
	nativeFrame                    C.uint64_t
	nativeIdleSeconds              C.double
	frameRequested, frameCompleted C.uint32_t
	frameStatus                    C.int32_t
	cancelScope                    CancelScope
}

type requestState struct {
	used        bool
	accepted    bool
	control     bool
	input       bool
	token       usb.Token
	nativeSlot  int
	pipe        unsafe.Pointer
	buffer      []byte
	packetCount int
}

type interfaceSlot struct {
	used      bool
	claim     host.Claim
	number    uint8
	alternate uint8
	native    *C.SoftUSBInterface
}

type endpointSlot struct {
	used  bool
	claim host.Claim
	id    usb.EndpointID
	pipe  unsafe.Pointer
	desc  usb.EndpointDescriptor
}

var (
	callbackSessions sync.Map // uint64 -> *Session; callbacks carry only the integer key.
	callbackSerial   atomic.Uint64
)

// NewHost allocates the portable state arrays and preserves them until Close.
func NewHost(options Options) (*Host, error) {
	if options.AttachmentCapacity < 1 || options.AttachmentCapacity > 65536 ||
		options.InterfaceCapacity < 1 || options.EndpointCapacity < 1 {
		return nil, errors.New(
			"darwin: all Host capacities must be positive and bounded",
		)
	}
	h := &Host{options: options, sessions: make(map[DeviceID]*Session)}
	code := h.state.Init(
		make([]host.AttachmentRecord, options.AttachmentCapacity),
		make([]host.InterfaceRecord, options.InterfaceCapacity),
		make([]host.EndpointRecord, options.EndpointCapacity),
	)
	if code != usb.OK {
		return nil, fmt.Errorf("darwin: initialize host state: %s", code)
	}
	return h, nil
}

// Devices enumerates IOUSBHostDevice services without opening or capturing
// them. Registry IDs are valid only for the observed service lifetime.
func (h *Host) Devices() ([]DeviceInfo, error) {
	if h == nil || h.closed {
		return nil, errors.New("darwin: host is closed")
	}
	var count C.size_t
	var cause C.int64_t
	status := C.softusb_enumerate(nil, 0, &count, &cause)
	if status != 0 {
		return nil, NativeError{
			Operation: "enumerate devices",
			Cause:     int64(cause),
		}
	}
	if uint64(count) > uint64(math.MaxInt) {
		return nil, errors.New("darwin: device list exceeds addressable memory")
	}
	ids := make([]C.uint64_t, int(count))
	if len(ids) != 0 {
		status = C.softusb_enumerate(
			&ids[0],
			C.size_t(len(ids)),
			&count,
			&cause,
		)
		if status != 0 {
			return nil, NativeError{
				Operation: "enumerate devices",
				Cause:     int64(cause),
			}
		}
	}
	devices := make([]DeviceInfo, len(ids))
	for i := range ids {
		devices[i].ID = DeviceID(ids[i])
	}
	return devices, nil
}

// Inspect reads cached IOKit registry properties for id without opening or
// capturing the device.
func (h *Host) Inspect(id DeviceID) (DeviceSummary, error) {
	if h == nil || h.closed {
		return DeviceSummary{}, errors.New("darwin: host is closed")
	}
	var raw C.SoftUSBDeviceSummary
	var cause C.int64_t
	if status := C.softusb_inspect_device(C.uint64_t(id), &raw, &cause); status != 0 {
		return DeviceSummary{}, NativeError{
			Operation: "inspect device",
			Cause:     int64(cause),
		}
	}
	speed, _ := speedFromNative(uint32(raw.native_speed))
	desc := usb.DeviceDescriptor{
		USB:               uint16(raw.bcd_usb),
		Class:             uint8(raw.device_class),
		Subclass:          uint8(raw.device_subclass),
		Protocol:          uint8(raw.device_protocol),
		MaxPacketSize0:    uint8(raw.max_packet_size0),
		VendorID:          uint16(raw.vendor_id),
		ProductID:         uint16(raw.product_id),
		Device:            uint16(raw.bcd_device),
		NumConfigurations: uint8(raw.num_configurations),
	}
	return DeviceSummary{
		ID:           DeviceID(raw.registry_id),
		LocationID:   uint32(raw.location_id),
		VendorID:     desc.VendorID,
		ProductID:    desc.ProductID,
		Address:      uint8(raw.address),
		DeviceClass:  desc.Class,
		Device:       desc,
		Manufacturer: C.GoString(&raw.manufacturer[0]),
		Product:      C.GoString(&raw.product[0]),
		Serial:       C.GoString(&raw.serial[0]),
		Speed:        speed,
		NativeSpeed:  uint8(raw.native_speed),
	}, nil
}

// InspectConfig reads one kernel-cached configuration descriptor by zero-based
// index without opening or capturing the device (works on hubs and bound devices).
func (h *Host) InspectConfig(id DeviceID, index uint8) ([]byte, error) {
	if h == nil || h.closed {
		return nil, errors.New("darwin: host is closed")
	}
	var length C.size_t
	var cause C.int64_t
	buf := make([]byte, 4096)
	status := C.softusb_inspect_config(
		C.uint64_t(id),
		C.uint8_t(index),
		(*C.uint8_t)(unsafe.Pointer(&buf[0])),
		C.size_t(len(buf)),
		&length,
		&cause,
	)
	if status != 0 {
		return nil, NativeError{
			Operation: "inspect configuration descriptor",
			Cause:     int64(cause),
		}
	}
	if int(length) > len(buf) {
		return nil, errors.New("darwin: configuration descriptor exceeds buffer")
	}
	return buf[:int(length)], nil
}

// Open opens the exact IOKit service with no capture option. It does not select
// a configuration, claim an interface, reset the device, or detach a driver.
func (h *Host) Open(id DeviceID, options SessionOptions) (*Session, error) {
	if h == nil || h.closed {
		return nil, errors.New("darwin: host is closed")
	}
	if _, exists := h.sessions[id]; exists {
		return nil, usb.Busy
	}
	if h.domainNext >= math.MaxUint16 {
		return nil, usb.Exhausted
	}
	if len(options.NativeBufferLengths) == 0 || options.MaxIsoPackets < 0 ||
		uint64(
			options.MaxIsoPackets,
		) > math.MaxUint32 || options.TransferTimeout < 0 {
		return nil, errors.New(
			"darwin: invalid native buffer, iso packet, or timeout options",
		)
	}
	buffers := append([]int(nil), options.NativeBufferLengths...)
	var payloadQuota uint64
	for _, n := range buffers {
		if n < 0 || uint64(n) > uint64(math.MaxUint32) {
			return nil, errors.New(
				"darwin: native buffer length is outside the Pool limit",
			)
		}
		payloadQuota += uint64(n)
		if payloadQuota > uint64(math.MaxUint32) {
			return nil, errors.New(
				"darwin: native payload quota exceeds the Pool limit",
			)
		}
	}
	if options.MaxIsoPackets != 0 &&
		len(buffers) > math.MaxInt/options.MaxIsoPackets {
		return nil, errors.New("darwin: packet storage size overflows int")
	}
	callbackID := callbackSerial.Add(1)
	if callbackID == 0 {
		return nil, usb.Exhausted
	}
	var address C.uint64_t
	var nativeSpeed C.uint32_t
	var cause C.int64_t
	native := C.softusb_session_open(
		C.uint64_t(id),
		&address,
		&nativeSpeed,
		&cause,
	)
	if native == nil {
		err := NativeError{
			Operation: "open device without capture",
			Cause:     int64(cause),
		}
		return nil, err
	}
	speed, ok := speedFromNative(uint32(nativeSpeed))
	if !ok || address == 0 || address > 127 {
		C.softusb_session_destroy(native)
		return nil, usb.Unsupported
	}
	h.domainNext++
	attachment, code := h.state.Attach(
		uint16(h.domainNext),
		uint8(address),
		speed,
	)
	if code != usb.OK {
		C.softusb_session_destroy(native)
		return nil, code
	}
	s := &Session{
		owner:      h,
		id:         id,
		attachment: attachment,
		native:     native,
		callbackID: callbackID,
		speed:      speed,
		options:    options,
		requestLen: buffers,
		nativeBusy: make([]bool, len(buffers)),
		requestMap: make([]requestState, len(buffers)),
		requests:   make([]*C.SoftUSBRequest, len(buffers)),
		interfaces: make([]interfaceSlot, h.options.InterfaceCapacity),
		endpoints:  make([]endpointSlot, h.options.EndpointCapacity),
		events:     internal.NewEventQueue(len(buffers)),
		packetLens: make([]uint32, len(buffers)*options.MaxIsoPackets),
		packetTemp: make([]usb.PacketResult, options.MaxIsoPackets),
	}
	if value, view, raw, c := s.readConfiguration(); c != usb.OK {
		s.closeUnpublished()
		_ = h.state.Detach(attachment)
		return nil, NativeError{
			Operation: "read current configuration",
			Cause:     s.lastCause,
		}
	} else {
		s.configValue, s.configView, s.config = value, view, raw
		if value != 0 {
			if c = h.state.ObserveConfiguration(
				attachment,
				value,
			); c != usb.OK {
				s.closeUnpublished()
				_ = h.state.Detach(attachment)
				return nil, c
			}
		}
	}
	for n, length := range buffers {
		request := C.softusb_request_create(
			native,
			C.uint32_t(n),
			C.size_t(length),
			C.uint32_t(options.MaxIsoPackets),
			C.uint64_t(callbackID),
			&cause,
		)
		if request == nil {
			s.setCause(int64(cause))
			s.closeUnpublished()
			_ = h.state.Detach(attachment)
			return nil, NativeError{
				Operation: "allocate native request",
				Cause:     int64(cause),
			}
		}
		s.requests[n] = request
	}
	slots := make([]usb.RequestSlot, len(buffers))
	completions := make([]usb.CompletionRecord, len(buffers))
	packetStorage := make(
		[]usb.PacketResult,
		len(buffers)*options.MaxIsoPackets,
	)
	if code = s.pool.Init(
		slots,
		completions,
		packetStorage,
		uint32(len(buffers)),
		uint32(payloadQuota),
	); code != usb.OK {
		s.closeUnpublished()
		_ = h.state.Detach(attachment)
		return nil, code
	}
	s.runtime = host.Runtime{State: &h.state, Pool: &s.pool, Driver: s}
	callbackSessions.Store(callbackID, s)
	h.sessions[id] = s
	s.clearCause()
	return s, nil
}

// Runtime exposes the core runtime for bulk and interrupt endpoint transfers.
// Isochronous transfers use SubmitIso because the core Driver interface carries
// only packet count, not the required per-packet byte lengths.
func (s *Session) Runtime() *host.Runtime { return &s.runtime }

// Attachment returns the confirmed generation for this native device session.
func (s *Session) Attachment() usb.AttachmentID { return s.attachment }

// ActiveConfiguration returns the descriptor value confirmed by IOUSBHost.
func (s *Session) ActiveConfiguration() (uint8, bool) {
	return s.configValue, s.configValue != 0
}

// PowerSupport reports native idle-policy operations, not physical power state.
func (s *Session) PowerSupport() host.PowerCapabilities {
	if s == nil || !s.usable() {
		return host.PowerCapabilities{}
	}
	return internal.PowerSupport()
}

// PeriodicSupport reports the native periodic transfer and scheduling modes.
func (s *Session) PeriodicSupport() host.PeriodicCapabilities {
	if s == nil || !s.usable() {
		return host.PeriodicCapabilities{}
	}
	return internal.PeriodicSupport()
}

// IdleTimeout returns the claimed interface's requested idle suspend delay in
// seconds. IOUSBHost does not expose a device-wide query through this adapter.
func (s *Session) IdleTimeout(claim host.Claim) (float64, usb.Code) {
	if !s.usable() {
		return 0, usb.InvalidState
	}
	iface := s.findInterface(claim)
	if iface == nil {
		return 0, usb.Stale
	}
	if status := C.softusb_interface_idle_timeout(
		iface.native,
		&s.nativeIdleSeconds,
		&s.nativeCause,
	); status != 0 {
		s.setCause(int64(s.nativeCause))
		return 0, usb.IOFailure
	}
	s.clearCause()
	return float64(s.nativeIdleSeconds), usb.OK
}

// SetIdleTimeout sets the claimed interface's requested idle suspend delay in
// seconds. The native policy delays suspend after all interface pipes go idle;
// it does not force suspend or enable remote wake.
func (s *Session) SetIdleTimeout(claim host.Claim, seconds float64) usb.Code {
	if !s.usable() {
		return usb.InvalidState
	}
	iface := s.findInterface(claim)
	if iface == nil {
		return usb.Stale
	}
	if status := C.softusb_interface_set_idle_timeout(
		iface.native,
		C.double(seconds),
		&s.nativeCause,
	); status != 0 {
		s.setCause(int64(s.nativeCause))
		return usb.IOFailure
	}
	s.clearCause()
	return usb.OK
}

// NativeCause returns the most recent native IOReturn, if an operation set one.
func (s *Session) NativeCause() (int64, bool) { return s.lastCause, s.hasCause }

// LastCancelScope reports the native abort scope from the last cancellation.
func (s *Session) LastCancelScope() CancelScope { return s.cancelScope }

// Configure explicitly selects a configuration. It requires no claimed
// interfaces or accepted transfers, and updates State only after the native
// configuration descriptor confirms the requested value.
func (s *Session) Configure(value uint8) usb.Code {
	if !s.usable() || value == 0 || s.active != 0 || s.hasInterfaces() {
		return usb.InvalidState
	}
	var cause C.int64_t
	if status := C.softusb_session_configure(
		s.native,
		C.uint8_t(value),
		&cause,
	); status != 0 {
		s.setCause(int64(cause))
		return usb.IOFailure
	}
	confirmed, view, raw, code := s.readConfiguration()
	if code != usb.OK || confirmed != value {
		s.pool.StopAccepting()
		return usb.AdapterFault
	}
	if code = s.owner.state.ObserveConfiguration(
		s.attachment,
		confirmed,
	); code != usb.OK {
		s.pool.StopAccepting()
		return code
	}
	s.configValue, s.configView, s.config = confirmed, view, raw
	s.clearCause()
	return usb.OK
}

// ClaimInterface explicitly opens one currently observed interface service.
// It does not capture a kernel driver. The returned claim is generation-bound.
func (s *Session) ClaimInterface(
	number, alternate uint8,
) (host.Claim, usb.Code) {
	if !s.usable() || s.configValue == 0 {
		return host.Claim{}, usb.InvalidState
	}
	if _, ok := s.configView.Interface(number, alternate); !ok {
		return host.Claim{}, usb.Malformed
	}
	free := -1
	for i := range s.interfaces {
		if !s.interfaces[i].used && free < 0 {
			free = i
		}
	}
	if free < 0 {
		return host.Claim{}, usb.Exhausted
	}
	var cause C.int64_t
	native := C.softusb_interface_open(s.native, C.uint8_t(number),
		C.uint8_t(alternate), &cause)
	if native == nil {
		s.setCause(int64(cause))
		return host.Claim{}, usb.IOFailure
	}
	var actualNumber, actualAlternate C.uint8_t
	if status := C.softusb_interface_descriptor(
		native,
		&actualNumber,
		&actualAlternate,
		&cause,
	); status != 0 || uint8(actualNumber) != number ||
		uint8(actualAlternate) != alternate {
		C.softusb_interface_destroy(native)
		s.setCause(int64(cause))
		return host.Claim{}, usb.AdapterFault
	}
	claim, code := s.owner.state.ObserveClaim(s.attachment, s.configView,
		number, alternate)
	if code != usb.OK {
		C.softusb_interface_destroy(native)
		return host.Claim{}, code
	}
	s.interfaces[free] = interfaceSlot{
		used: true, claim: claim, number: number,
		alternate: alternate, native: native,
	}
	s.clearCause()
	return claim, usb.OK
}

// SelectAlternate changes one claimed interface and confirms the native
// descriptor before advancing its generation. IOUSBHost invalidates all old
// pipes, so the caller must bind new endpoint pipes after this method succeeds.
func (s *Session) SelectAlternate(
	claim host.Claim,
	alternate uint8,
) (host.Claim, usb.Code) {
	if !s.usable() || s.activeForClaim(claim) {
		return host.Claim{}, usb.Busy
	}
	iface := s.findInterface(claim)
	if iface == nil {
		return host.Claim{}, usb.Stale
	}
	if _, ok := s.configView.Interface(iface.number, alternate); !ok {
		return host.Claim{}, usb.Malformed
	}
	var cause C.int64_t
	if status := C.softusb_interface_select_alternate(iface.native,
		C.uint8_t(alternate), &cause); status != 0 {
		s.setCause(int64(cause))
		return host.Claim{}, usb.IOFailure
	}
	s.releaseEndpointPipes(claim)
	var number, actual C.uint8_t
	if status := C.softusb_interface_descriptor(
		iface.native,
		&number,
		&actual,
		&cause,
	); status != 0 || uint8(number) != iface.number || uint8(actual) != alternate {
		s.faulted.Store(true)
		s.setCause(int64(cause))
		return host.Claim{}, usb.AdapterFault
	}
	next, code := s.owner.state.ObserveAlternate(claim, s.configView, alternate)
	if code != usb.OK {
		s.faulted.Store(true)
		return host.Claim{}, code
	}
	iface.claim = next
	iface.alternate = alternate
	s.clearCause()
	return next, usb.OK
}

// BindEndpoints obtains native pipes for every endpoint in the confirmed
// alternate setting and binds each to the current State generation.
func (s *Session) BindEndpoints(claim host.Claim) ([]usb.EndpointID, usb.Code) {
	if !s.usable() {
		return nil, usb.InvalidState
	}
	iface := s.findInterface(claim)
	if iface == nil {
		return nil, usb.Stale
	}
	number := s.configView.EndpointCount(iface.number, iface.alternate)
	ids := make([]usb.EndpointID, 0, int(number))
	for ordinal := uint8(0); ordinal < number; ordinal++ {
		desc, ok := s.configView.Endpoint(
			iface.number,
			iface.alternate,
			ordinal,
		)
		if !ok {
			return nil, usb.Malformed
		}
		free := -1
		for n := range s.endpoints {
			if !s.endpoints[n].used {
				free = n
				break
			}
		}
		if free < 0 {
			return nil, usb.Exhausted
		}
		var cause C.int64_t
		pipe := C.softusb_pipe_copy(
			iface.native,
			C.uint8_t(desc.Address),
			&cause,
		)
		if pipe == nil {
			s.setCause(int64(cause))
			return nil, usb.IOFailure
		}
		id, code := s.owner.state.Bind(claim, s.configView, desc.Address)
		if code != usb.OK {
			C.softusb_object_release(pipe)
			return nil, code
		}
		s.endpoints[free] = endpointSlot{
			used: true, claim: claim,
			id: id, pipe: pipe, desc: desc,
		}
		ids = append(ids, id)
	}
	s.clearCause()
	return ids, usb.OK
}

// ReleaseInterface closes one explicit interface session after all requests on
// its pipes have retired. It leaves unrelated interfaces live.
func (s *Session) ReleaseInterface(claim host.Claim) usb.Code {
	iface := s.findInterface(claim)
	if iface == nil {
		return usb.Stale
	}
	if s.activeForClaim(claim) {
		return usb.Busy
	}
	s.releaseEndpointPipes(claim)
	C.softusb_interface_destroy(iface.native)
	*iface = interfaceSlot{}
	return s.owner.state.ReleaseClaim(claim)
}

// ClearHalt uses native pipe recovery after all requests on that pipe retire.
func (s *Session) ClearHalt(endpoint usb.EndpointID) usb.Code {
	if !s.usable() {
		return usb.InvalidState
	}
	desc, code := s.owner.state.EndpointDescriptor(endpoint)
	if code != usb.OK {
		return code
	}
	if desc.TransferType() != usb.Bulk && desc.TransferType() != usb.Interrupt {
		return usb.Unsupported
	}
	pipe := s.pipeFor(endpoint)
	if pipe == nil {
		return usb.Stale
	}
	if s.pipeHasActiveRequest(pipe) {
		return usb.Busy
	}
	s.nativeCause = 0
	if C.softusb_pipe_clear_stall(pipe, &s.nativeCause) != 0 {
		s.setCause(int64(s.nativeCause))
		return usb.IOFailure
	}
	s.clearCause()
	return usb.OK
}

// CurrentFrame queries IOUSBHostObject.frameNumberWithTime: for the current USB
// frame number; the native value excludes microframes.
func (s *Session) CurrentFrame() (uint64, usb.Code) {
	if !s.usable() {
		return 0, usb.InvalidState
	}
	if status := C.softusb_session_current_frame(
		s.native,
		&s.nativeFrame,
		&s.nativeCause,
	); status != 0 {
		s.setCause(int64(s.nativeCause))
		return 0, usb.IOFailure
	}
	s.clearCause()
	return uint64(s.nativeFrame), usb.OK
}

// SubmitIso submits one asynchronous isochronous transfer. packetLengths gives
// the requested byte count for every packet; its sum must equal len(buffer).
// firstFrame is passed unchanged to IOUSBHost. Zero means next available frame
// only on controllers for which Apple documents that behavior (XHCI).
func (s *Session) SubmitIso(endpoint usb.EndpointID, buffer []byte,
	packetLengths []int, firstFrame uint64,
) (usb.Token, usb.Code) {
	if !s.usable() || len(packetLengths) == 0 ||
		len(packetLengths) > s.options.MaxIsoPackets {
		return usb.Token{}, usb.Unsupported
	}
	desc, code := s.owner.state.EndpointDescriptor(endpoint)
	if code != usb.OK {
		return usb.Token{}, code
	}
	if desc.TransferType() != usb.Isochronous {
		return usb.Token{}, usb.Malformed
	}
	pipe := s.pipeFor(endpoint)
	if pipe == nil {
		return usb.Token{}, usb.Stale
	}
	requestSlot := s.findNativeSlot(len(buffer))
	if requestSlot < 0 {
		return usb.Token{}, usb.Exhausted
	}
	var total uint64
	for i, length := range packetLengths {
		if length < 0 || uint64(length) > math.MaxUint32 ||
			total+uint64(length) > uint64(len(buffer)) {
			return usb.Token{}, usb.Malformed
		}
		total += uint64(length)
		s.packetLens[i] = uint32(length)
	}
	if total != uint64(len(buffer)) {
		return usb.Token{}, usb.Malformed
	}
	token, code := s.pool.Begin(endpoint, buffer, len(packetLengths), 1)
	if code != usb.OK {
		return usb.Token{}, code
	}
	native := s.requests[requestSlot]
	if desc.Address.Direction() == usb.Out {
		if c := s.copyIn(native, buffer); c != usb.OK {
			_ = s.pool.ResolveSubmit(token, false)
			return usb.Token{}, c
		}
	}
	s.nativeCause = 0
	status := C.softusb_request_submit_iso(
		native,
		pipe,
		(*C.uint32_t)(
			unsafe.Pointer(&s.packetLens[0]),
		),
		C.uint32_t(len(packetLengths)),
		C.uint64_t(
			firstFrame,
		),
		C.uint32_t(token.Slot),
		C.uint64_t(token.Generation),
		&s.nativeCause,
	)
	runtime.KeepAlive(s.packetLens)
	accepted := status == 0
	if accepted {
		s.reserveRequest(
			token,
			requestSlot,
			pipe,
			buffer,
			false,
			len(packetLengths),
			desc.Address.Direction() == usb.In,
		)
		s.active++
	} else {
		s.setCause(int64(s.nativeCause))
	}
	if c := s.pool.ResolveSubmit(token, accepted); c != usb.OK {
		s.faulted.Store(true)
		return token, c
	}
	if !accepted {
		return usb.Token{}, usb.IOFailure
	}
	s.clearCause()
	return token, usb.OK
}

// SubmitControl enqueues a request on EP0 through IOUSBHostObject. It uses a
// private endpoint-zero ID because [host.Runtime] requires a descriptor-bound
// nonzero endpoint. Data length must equal the SETUP wLength exactly.
func (s *Session) SubmitControl(
	setup usb.Setup,
	buffer []byte,
) (usb.Token, usb.Code) {
	if !s.usable() || int(setup.Length) != len(buffer) {
		return usb.Token{}, usb.Malformed
	}
	if setup.RequestType&0x60 == 0x60 || setup.RequestType&31 > 2 {
		return usb.Token{}, usb.Unsupported
	}
	if setup.RequestType&0x60 == 0 {
		if setup.RequestType&0x80 == 0 ||
			(setup.Request != 0 && setup.Request != 6 && setup.Request != 8 && setup.Request != 10 && setup.Request != 12) {
			return usb.Token{}, usb.Unsupported
		}
	}
	switch setup.RequestType & 31 {
	case 1:
		owned := false
		for i := range s.interfaces {
			if s.interfaces[i].used &&
				s.interfaces[i].number == uint8(setup.Index) {
				owned = true
				break
			}
		}
		if !owned {
			return usb.Token{}, usb.InvalidState
		}
	case 2:
		address := usb.EndpointAddress(uint8(setup.Index))
		if !address.Valid() {
			return usb.Token{}, usb.Malformed
		}
		owned := address.Number() == 0
		for i := range s.endpoints {
			if s.endpoints[i].used && s.endpoints[i].id.Address == address {
				owned = true
				break
			}
		}
		if !owned {
			return usb.Token{}, usb.InvalidState
		}
	}
	requestSlot := s.findNativeSlot(len(buffer))
	if requestSlot < 0 {
		return usb.Token{}, usb.Exhausted
	}
	endpoint := usb.EndpointID{
		Attachment: s.attachment,
		Epoch:      s.attachment.Generation,
		Address:    usb.EndpointAddress(setup.RequestType & byte(usb.In)),
	}
	token, code := s.pool.Begin(endpoint, buffer, 0, 1)
	if code != usb.OK {
		return usb.Token{}, code
	}
	native := s.requests[requestSlot]
	if setup.RequestType&byte(usb.In) == 0 {
		if c := s.copyIn(native, buffer); c != usb.OK {
			_ = s.pool.ResolveSubmit(token, false)
			return usb.Token{}, c
		}
	}
	s.nativeCause = 0
	status := C.softusb_request_submit_control(
		native,
		C.uint8_t(setup.RequestType),
		C.uint8_t(
			setup.Request,
		),
		C.uint16_t(setup.Value),
		C.uint16_t(setup.Index),
		C.uint16_t(
			setup.Length,
		),
		C.uint32_t(token.Slot),
		C.uint64_t(token.Generation),
		C.double(s.options.TransferTimeout.Seconds()),
		&s.nativeCause,
	)
	accepted := status == 0
	if accepted {
		s.reserveRequest(
			token,
			requestSlot,
			nil,
			buffer,
			true,
			0,
			setup.RequestType&byte(usb.In) != 0,
		)
		s.active++
	} else {
		s.setCause(int64(s.nativeCause))
	}
	if c := s.pool.ResolveSubmit(token, accepted); c != usb.OK {
		s.faulted.Store(true)
		return token, c
	}
	if !accepted {
		return usb.Token{}, usb.IOFailure
	}
	s.clearCause()
	return token, usb.OK
}

// Drain applies queued callback records to Pool on the owner goroutine. It does
// not block. A queue overflow is an adapter fault, and native storage remains
// retained until an explicit safe close can prove all callbacks drained.
func (s *Session) Drain() (int, usb.Code) {
	if s == nil {
		return 0, usb.InvalidState
	}
	if s.events.Overflowed() {
		s.faulted.Store(true)
		return 0, usb.AdapterFault
	}
	n := 0
	for {
		event, ok := s.events.Pop()
		if !ok {
			break
		}
		if code := s.processEvent(event); code != usb.OK {
			return n, code
		}
		n++
	}
	return n, s.detachRemoved()
}

// NativeUnits implements [host.Driver]. A Pool reservation consumes one stable
// native request object. Isochronous Runtime.Submit is rejected because it
// lacks
// packet lengths; use SubmitIso instead.
func (s *Session) NativeUnits(
	endpoint usb.EndpointID,
	bytes, packets int,
) (uint32, usb.Code) {
	if !s.usable() {
		return 0, usb.InvalidState
	}
	if packets != 0 {
		return 0, usb.Unsupported
	}
	if _, code := s.owner.state.EndpointDescriptor(endpoint); code != usb.OK {
		return 0, code
	}
	if s.findNativeSlot(bytes) < 0 {
		return 0, usb.Exhausted
	}
	return 1, usb.OK
}

// Submit implements [host.Driver]. IOUSBHost rejects are reported as rejection;
// the native error cause remains available through NativeCause.
func (s *Session) Submit(token usb.Token, endpoint usb.EndpointID,
	buffer []byte, packets int,
) usb.Code {
	if !s.usable() || packets != 0 {
		return usb.Unsupported
	}
	desc, code := s.owner.state.EndpointDescriptor(endpoint)
	if code != usb.OK {
		return code
	}
	if desc.TransferType() != usb.Bulk && desc.TransferType() != usb.Interrupt {
		return usb.Unsupported
	}
	pipe := s.pipeFor(endpoint)
	if pipe == nil {
		return usb.Stale
	}
	nativeSlot := s.findNativeSlot(len(buffer))
	if nativeSlot < 0 {
		return usb.Exhausted
	}
	native := s.requests[nativeSlot]
	if desc.Address.Direction() == usb.Out {
		if c := s.copyIn(native, buffer); c != usb.OK {
			return c
		}
	}
	s.nativeCause = 0
	status := C.softusb_request_submit_pipe(
		native,
		pipe,
		C.uint32_t(token.Slot),
		C.uint64_t(
			token.Generation,
		),
		C.double(s.options.TransferTimeout.Seconds()),
		&s.nativeCause,
	)
	if status != 0 {
		s.setCause(int64(s.nativeCause))
		return usb.IOFailure
	}
	s.reserveRequest(
		token,
		nativeSlot,
		pipe,
		buffer,
		false,
		0,
		desc.Address.Direction() == usb.In,
	)
	s.active++
	s.clearCause()
	return usb.OK
}

// Cancel implements [host.Driver]. IOUSBHost aborts every request pending on the
// request's pipe; control requests use device-wide EP0 abort. Sibling callbacks
// remain accepted and must still be drained and recorded.
func (s *Session) Cancel(token usb.Token) usb.Code {
	if s == nil || s.closed {
		return usb.InvalidState
	}
	if uint64(token.Slot) >= uint64(len(s.requestMap)) {
		return usb.Stale
	}
	request := &s.requestMap[token.Slot]
	if !request.used || !request.accepted || request.token != token {
		return usb.InvalidState
	}
	s.nativeCause = 0
	var status C.int32_t
	if request.control {
		s.cancelScope = CancelScopeControlEndpoint
		status = C.softusb_device_abort(s.native, &s.nativeCause)
	} else {
		s.cancelScope = CancelScopePipe
		status = C.softusb_pipe_abort(request.pipe, &s.nativeCause)
	}
	if status != 0 {
		s.setCause(int64(s.nativeCause))
		return usb.IOFailure
	}
	s.clearCause()
	return usb.OK
}

// CancelRequest records stop intent before invoking the native abort scope.
func (s *Session) CancelRequest(token usb.Token) usb.Code {
	if code := s.pool.Cancel(token); code != usb.OK {
		return code
	}
	return s.Cancel(token)
}

// Close stops admission, aborts each active pipe/device request set away from
// the completion queue, drains every accepted callback, then releases native
// objects. It leaves unconsumed Pool results and their caller-buffer leases
// available through Runtime().Pool after close.
func (s *Session) Close() usb.Code {
	if s == nil || s.closed {
		return usb.OK
	}
	if s.faulted.Load() || s.events.Overflowed() {
		return usb.AdapterFault
	}
	s.closing = true
	s.pool.StopAccepting()
	if _, code := s.Drain(); code != usb.OK {
		return code
	}
	for i := range s.requestMap {
		r := &s.requestMap[i]
		if r.used && r.accepted {
			if code := s.pool.Cancel(r.token); code != usb.OK {
				return code
			}
		}
	}
	var firstCause int64
	for i := range s.endpoints {
		endpoint := &s.endpoints[i]
		if !endpoint.used || !s.pipeHasActiveRequest(endpoint.pipe) {
			continue
		}
		var cause C.int64_t
		if C.softusb_pipe_abort(endpoint.pipe, &cause) != 0 && firstCause == 0 {
			firstCause = int64(cause)
		}
	}
	controlActive := false
	for i := range s.requestMap {
		if s.requestMap[i].used && s.requestMap[i].accepted &&
			s.requestMap[i].control {
			controlActive = true
			break
		}
	}
	if controlActive {
		var cause C.int64_t
		if C.softusb_device_abort(s.native, &cause) != 0 && firstCause == 0 {
			firstCause = int64(cause)
		}
	}
	if firstCause != 0 {
		s.setCause(firstCause)
		return usb.IOFailure
	}
	for s.active != 0 {
		if s.events.Overflowed() {
			s.faulted.Store(true)
			return usb.AdapterFault
		}
		if event, ok := s.events.Pop(); ok {
			if code := s.processEvent(event); code != usb.OK {
				return code
			}
			continue
		}
		event := s.events.WaitPop()
		if code := s.processEvent(event); code != usb.OK {
			return code
		}
	}
	C.softusb_session_sync_queue(s.native)
	callbackSessions.Delete(s.callbackID)
	for i := range s.endpoints {
		if s.endpoints[i].used {
			C.softusb_object_release(s.endpoints[i].pipe)
			s.endpoints[i] = endpointSlot{}
		}
	}
	for i := range s.interfaces {
		if s.interfaces[i].used {
			C.softusb_interface_destroy(s.interfaces[i].native)
			_ = s.owner.state.ReleaseClaim(s.interfaces[i].claim)
			s.interfaces[i] = interfaceSlot{}
		}
	}
	for i := range s.requests {
		if s.requests[i] != nil {
			C.softusb_request_destroy(s.requests[i])
			s.requests[i] = nil
		}
	}
	C.softusb_session_destroy(s.native)
	s.native = nil
	if !s.detached {
		if code := s.owner.state.Detach(s.attachment); code != usb.OK {
			s.faulted.Store(true)
			return code
		}
		s.detached = true
	}
	delete(s.owner.sessions, s.id)
	s.closed = true
	s.clearCause()
	return usb.OK
}

func (s *Session) readConfiguration() (uint8, usb.ConfigView, []byte, usb.Code) {
	var value C.uint8_t
	var length C.size_t
	var cause C.int64_t
	if status := C.softusb_session_configuration(s.native, &value, nil, 0,
		&length, &cause); status != 0 {
		s.setCause(int64(cause))
		return 0, usb.ConfigView{}, nil, usb.IOFailure
	}
	if length == 0 {
		s.clearCause()
		return 0, usb.ConfigView{}, nil, usb.OK
	}
	if uint64(length) > uint64(math.MaxInt) {
		return 0, usb.ConfigView{}, nil, usb.Malformed
	}
	raw := make([]byte, int(length))
	if status := C.softusb_session_configuration(
		s.native,
		&value,
		(*C.uint8_t)(
			unsafe.Pointer(&raw[0]),
		),
		C.size_t(len(raw)),
		&length,
		&cause,
	); status != 0 {
		s.setCause(int64(cause))
		return 0, usb.ConfigView{}, nil, usb.IOFailure
	}
	view, code := usb.ParseConfig(raw, s.speed)
	if code != usb.OK || view.Value() != uint8(value) {
		s.setCause(0)
		return 0, usb.ConfigView{}, nil, usb.Malformed
	}
	s.clearCause()
	return uint8(value), view, raw, usb.OK
}

func (s *Session) processEvent(event internal.Event) usb.Code {
	if uint64(event.PoolSlot) >= uint64(len(s.requestMap)) ||
		int(event.NativeSlot) >= len(s.requests) {
		s.faulted.Store(true)
		return usb.AdapterFault
	}
	state := &s.requestMap[event.PoolSlot]
	if !state.used || !state.accepted ||
		state.token.Generation != event.Generation ||
		state.nativeSlot != int(event.NativeSlot) {
		s.faulted.Store(true)
		return usb.AdapterFault
	}
	token := state.token
	if event.Bytes > uint64(len(state.buffer)) {
		s.faulted.Store(true)
		return usb.AdapterFault
	}
	status := internal.NativeStatus(event.Status)
	if status == usb.Disconnected {
		s.removed = true
		s.pool.StopAccepting()
	}
	result := usb.Result{
		Bytes:  int(event.Bytes),
		Status: status,
		Cause:  int64(event.Status),
	}
	native := s.requests[state.nativeSlot]
	if state.packetCount == 0 {
		if len(state.buffer) != 0 && state.input {
			if code := s.copyOut(
				native,
				0,
				state.buffer[:int(event.Bytes)],
			); code != usb.OK {
				result.Status = usb.AdapterFault
				result.Cause = s.lastCause
				s.faulted.Store(true)
			}
		}
	} else {
		offset, total := 0, uint64(0)
		for i := 0; i < state.packetCount; i++ {
			s.frameRequested, s.frameCompleted = 0, 0
			s.frameStatus = 0
			s.nativeCause = 0
			if C.softusb_request_iso_result(
				native,
				C.uint32_t(i),
				&s.frameRequested,
				&s.frameCompleted,
				&s.frameStatus,
				&s.nativeCause,
			) != 0 ||
				s.frameCompleted > s.frameRequested ||
				uint64(s.frameRequested) > uint64(len(state.buffer)-offset) {
				s.faulted.Store(true)
				return usb.AdapterFault
			}
			requested, completed, frameStatus := s.frameRequested, s.frameCompleted, s.frameStatus
			s.packetTemp[i] = usb.PacketResult{
				Bytes:  int(completed),
				Status: internal.NativeStatus(int32(frameStatus)),
				Cause:  int64(int32(frameStatus)),
			}
			if state.buffer != nil && len(state.buffer) != 0 &&
				state.input && completed != 0 {
				if code := s.copyOut(
					native,
					offset,
					state.buffer[offset:offset+int(completed)],
				); code != usb.OK {
					s.faulted.Store(true)
					return usb.AdapterFault
				}
			}
			if total+uint64(completed) > math.MaxInt {
				s.faulted.Store(true)
				return usb.AdapterFault
			}
			total += uint64(completed)
			offset += int(requested)
		}
		if total != event.Bytes {
			s.faulted.Store(true)
			return usb.AdapterFault
		}
		result.Bytes = int(total)
		result.Packets = s.packetTemp[:state.packetCount]
	}
	if code := s.pool.Record(token, result); code != usb.OK {
		s.faulted.Store(true)
		return code
	}
	if code := s.pool.Retire(token); code != usb.OK {
		s.faulted.Store(true)
		return code
	}
	s.nativeBusy[state.nativeSlot] = false
	*state = requestState{}
	s.active--
	if s.active < 0 {
		s.faulted.Store(true)
		return usb.AdapterFault
	}
	return usb.OK
}

func (s *Session) reserveRequest(
	token usb.Token,
	nativeSlot int,
	pipe unsafe.Pointer,
	buffer []byte,
	control bool,
	packetCount int,
	input bool,
) {
	if uint64(token.Slot) >= uint64(len(s.requestMap)) || nativeSlot < 0 ||
		nativeSlot >= len(s.nativeBusy) || s.nativeBusy[nativeSlot] {
		s.faulted.Store(true)
		return
	}
	s.nativeBusy[nativeSlot] = true
	s.requestMap[token.Slot] = requestState{
		used: true, accepted: true,
		control: control, token: token, nativeSlot: nativeSlot, pipe: pipe,
		buffer: buffer, packetCount: packetCount, input: input,
	}
}

func (s *Session) findNativeSlot(length int) int {
	for i, configured := range s.requestLen {
		if !s.nativeBusy[i] && configured == length {
			return i
		}
	}
	return -1
}

func (s *Session) pipeFor(id usb.EndpointID) unsafe.Pointer {
	for i := range s.endpoints {
		if s.endpoints[i].used && s.endpoints[i].id == id {
			return s.endpoints[i].pipe
		}
	}
	return nil
}

func (s *Session) findInterface(claim host.Claim) *interfaceSlot {
	for i := range s.interfaces {
		if s.interfaces[i].used && s.interfaces[i].claim == claim {
			return &s.interfaces[i]
		}
	}
	return nil
}

func (s *Session) releaseEndpointPipes(claim host.Claim) {
	for i := range s.endpoints {
		if s.endpoints[i].used && s.endpoints[i].claim == claim {
			C.softusb_object_release(s.endpoints[i].pipe)
			s.endpoints[i] = endpointSlot{}
		}
	}
}

func (s *Session) activeForClaim(claim host.Claim) bool {
	for i := range s.requestMap {
		r := &s.requestMap[i]
		if r.used && r.accepted {
			if r.control {
				return true
			}
			for n := range s.endpoints {
				if s.endpoints[n].used && s.endpoints[n].claim == claim &&
					s.endpoints[n].pipe == r.pipe {
					return true
				}
			}
		}
	}
	return false
}

func (s *Session) pipeHasActiveRequest(pipe unsafe.Pointer) bool {
	for i := range s.requestMap {
		if s.requestMap[i].used && s.requestMap[i].accepted &&
			s.requestMap[i].pipe == pipe {
			return true
		}
	}
	return false
}

func (s *Session) hasInterfaces() bool {
	for i := range s.interfaces {
		if s.interfaces[i].used {
			return true
		}
	}
	return false
}

func (s *Session) copyIn(native *C.SoftUSBRequest, buffer []byte) usb.Code {
	var source unsafe.Pointer
	if len(buffer) != 0 {
		source = unsafe.Pointer(&buffer[0])
	}
	s.nativeCause = 0
	if C.softusb_request_copy_in(
		native,
		source,
		C.size_t(len(buffer)),
		&s.nativeCause,
	) != 0 {
		s.setCause(int64(s.nativeCause))
		return usb.IOFailure
	}
	runtime.KeepAlive(buffer)
	return usb.OK
}

func (s *Session) copyOut(
	native *C.SoftUSBRequest,
	offset int,
	buffer []byte,
) usb.Code {
	var destination unsafe.Pointer
	if len(buffer) != 0 {
		destination = unsafe.Pointer(&buffer[0])
	}
	s.nativeCause = 0
	if C.softusb_request_copy_out(
		native,
		destination,
		C.size_t(offset),
		C.size_t(len(buffer)),
		&s.nativeCause,
	) != 0 {
		s.setCause(int64(s.nativeCause))
		return usb.IOFailure
	}
	runtime.KeepAlive(buffer)
	return usb.OK
}

func (s *Session) usable() bool {
	return s != nil && s.native != nil && !s.closed && !s.closing &&
		!s.faulted.Load() && s.pool.Accepting()
}

func (s *Session) detachRemoved() usb.Code {
	if s.removed && s.active == 0 && !s.detached {
		if code := s.owner.state.Detach(s.attachment); code != usb.OK {
			s.faulted.Store(true)
			return code
		}
		s.detached = true
	}
	return usb.OK
}

func (s *Session) closeUnpublished() {
	for i := range s.requests {
		if s.requests[i] != nil {
			C.softusb_request_destroy(s.requests[i])
			s.requests[i] = nil
		}
	}
	if s.native != nil {
		C.softusb_session_destroy(s.native)
		s.native = nil
	}
}

func (s *Session) setCause(
	cause int64,
) {
	s.lastCause, s.hasCause = cause, true
}
func (s *Session) clearCause() { s.lastCause, s.hasCause = 0, false }

func speedFromNative(value uint32) (usb.Speed, bool) {
	switch value {
	case 1: // kIOUSBHostConnectionSpeedFull
		return usb.Full, true
	case 2: // kIOUSBHostConnectionSpeedLow
		return usb.Low, true
	case 3: // kIOUSBHostConnectionSpeedHigh
		return usb.High, true
	default:
		return 0, false
	}
}

// Close releases a Host after every session has closed. It does not change
// device configurations or driver bindings.
func (h *Host) Close() usb.Code {
	if h == nil || h.closed {
		return usb.OK
	}
	if len(h.sessions) != 0 {
		return usb.Busy
	}
	h.closed = true
	return usb.OK
}

// DeviceID.String formats the native registry entry ID for explicit selection.
func (id DeviceID) String() string { return fmt.Sprintf("%d", uint64(id)) }

// softusbGoEvent is called by Objective-C blocks with scalar values only.
// It never calls [host.State], Runtime, or [usb.Pool].
//
//export softusbGoEvent
func softusbGoEvent(callbackID C.uint64_t, poolSlot C.uint32_t,
	nativeSlot C.uint32_t, generation C.uint64_t, status C.int32_t,
	bytes C.uint64_t,
) {
	value, ok := callbackSessions.Load(uint64(callbackID))
	if !ok {
		return
	}
	session := value.(*Session)
	if !session.events.Push(internal.Event{
		PoolSlot:   uint32(poolSlot),
		NativeSlot: uint32(nativeSlot), Generation: uint64(generation),
		Status: int32(status), Bytes: uint64(bytes),
	}) {
		session.faulted.Store(true)
	}
}
