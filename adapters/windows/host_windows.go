//go:build windows && (amd64 || arm64)

package windows

import (
	"encoding/binary"
	"strings"
	"time"
	"unsafe"

	"github.com/ardnew/softusb/host"
	"github.com/ardnew/softusb/usb"
)

const (
	connectionMonitorBufferBytes = 4096
)

// DeviceInfo is one SetupAPI and hub observation. It is not an open claim.
// Open rechecks its interface instance and live hub connection before use.
type DeviceInfo struct {
	Path          string
	InterfaceGUID GUID
	InstanceID    string
	BusID         string
	Address       uint8
	VendorID      uint16
	ProductID     uint16
	Speed         usb.Speed
	Configuration uint8
	identity      deviceIdentity
}

type deviceIdentity struct {
	devInst uint32
	parent  uint32
	port    uint32
	hubPath string
	device  usb.DeviceDescriptor
}

// Host preserves attachment generations across closed sessions and reconnects.
// All Host and Session methods, including Pool reads, have one logical owner.
// Do not copy an initialized Host or Session.
type Host struct {
	state       host.State
	domains     []busDomain
	domainCount int
}

type busDomain struct {
	id    uint16
	busID string
}

func periodicCapabilities(
	interrupt, isochronousIN bool,
) host.PeriodicCapabilities {
	caps := host.PeriodicCapabilities{Interrupt: interrupt}
	if isochronousIN {
		caps.IsochronousIN = true
		caps.Scheduling = host.IsoASAP
		caps.ContinueStream = true
	}
	return caps
}

func powerCapabilities(available bool) host.PowerCapabilities {
	if !available {
		return host.PowerCapabilities{}
	}
	return host.PowerCapabilities{
		IdleScope: host.IdleDevicePolicy,
		IdleDelay: true,
	}
}

// NewHost allocates bounded attachment and descriptor-state tables.
func NewHost(devices int) (*Host, error) {
	if devices < 1 || devices > 128 {
		return nil, usb.Malformed
	}
	h := &Host{domains: make([]busDomain, devices)}
	if c := h.state.Init(
		make([]host.AttachmentRecord, devices),
		make([]host.InterfaceRecord, devices*256),
		make([]host.EndpointRecord, devices*30),
	); c != usb.OK {
		return nil, c
	}
	return h, nil
}

func validGUID(g GUID) bool { return g != (GUID{}) }

func (h *Host) busDomain(busID string) (uint16, error) {
	for i := range h.domains[:h.domainCount] {
		if strings.EqualFold(h.domains[i].busID, busID) {
			return h.domains[i].id, nil
		}
	}
	if h.domainCount == len(h.domains) {
		return 0, usb.Exhausted
	}
	id := uint16(h.domainCount + 1)
	h.domains[h.domainCount] = busDomain{id: id, busID: busID}
	h.domainCount++
	return id, nil
}

type managedInterface struct {
	handle         uintptr
	association    int16
	defaultHandle  bool
	claimed        bool
	claim          host.Claim
	alternate      uint8
	alternateIndex uint8
}

type endpoint struct {
	id                      usb.EndpointID
	claim                   host.Claim
	descriptor              usb.EndpointDescriptor
	interfaceNumber         uint8
	interfaceHandle         uintptr
	pipeID                  uint8
	maximumBytesPerInterval uint32
	isochRegistrations      []uintptr
}

type nativeRequest struct {
	active          bool
	control         bool
	token           usb.Token
	buffer          []byte
	direction       usb.Direction
	transferType    usb.TransferType
	interfaceNumber uint8
	interfaceHandle uintptr
	pipeID          uint8
	packetCount     int
}

type nativeOperation struct {
	overlapped      *winOverlapped
	descriptor      *usbdIsoPacketDescriptor
	transferred     *uint32
	request         int
	interfaceHandle uintptr
	active          bool
}

// Session holds one overlapped file handle and fixed native arenas. Runtime is
// for bulk and interrupt endpoints. Use SubmitIso for explicit packet lengths
// and SubmitControl for endpoint zero. Opening does not change USB
// configuration.
type Session struct {
	Runtime            host.Runtime
	host               *Host
	pool               usb.Pool
	info               DeviceInfo
	attachment         usb.AttachmentID
	configuration      usb.ConfigView
	configurationRaw   []byte
	file               uintptr
	hubFile            uintptr
	defaultInterface   uintptr
	interfaces         [256]managedInterface
	endpoints          [32]endpoint
	limits             Limits
	payload            unsafe.Pointer
	payloadBytes       uint32
	native             unsafe.Pointer
	nativeBytes        uint32
	opStride           uintptr
	monitorBuffer      unsafe.Pointer
	monitorReturned    *uint32
	events             []uintptr
	requests           []nativeRequest
	operations         []nativeOperation
	packetResults      []usb.PacketResult
	isochRegistrations []uintptr
	isoInput           []uint32
	isoContinueStream  bool
	requestLengths     []uint32
	waitScratch        []uintptr
	waitCursor         int
	pending            int
	last               uint32
	closing            bool
	closed             bool
	disconnected       bool
	detached           bool
	poisoned           bool
}

// Open verifies the SetupAPI instance and hub-reported device generation before
// and after WinUSB initialization. It uses only configuration descriptor zero.
func (h *Host) Open(info DeviceInfo, limits Limits) (_ *Session, err error) {
	if h == nil || limits.Requests < 1 ||
		limits.Requests > maximumWaitObjects ||
		limits.TransferBytes < 1 ||
		limits.TransferBytes > 0x7fffffff ||
		limits.IsoPackets < 0 ||
		limits.IsoPackets > 1024 {
		return nil, usb.Malformed
	}
	if uint64(limits.Requests)*uint64(limits.TransferBytes) > 1<<30 {
		return nil, usb.Exhausted
	}
	current, err := inspectDevice(info)
	if err != nil {
		return nil, err
	}
	if current != info {
		return nil, usb.Stale
	}
	if info.Configuration == 0 {
		return nil, usb.Unsupported
	}
	configuration, raw, err := firstConfigurationFromInfo(info)
	if err != nil {
		return nil, err
	}
	if configuration.Value() != info.Configuration {
		return nil, usb.Unsupported
	}
	caps := usb.Capabilities{
		Mode:              usb.ManagedHost,
		Speeds:            1<<usb.Low | 1<<usb.Full | 1<<usb.High,
		Transfers:         1<<usb.Control | 1<<usb.Isochronous | 1<<usb.Bulk | 1<<usb.Interrupt,
		Configurations:    usb.FirstConfiguration,
		AlternateSettings: true,
		MaxInterfaces:     255,
		MaxIN:             15,
		MaxOUT:            15,
		MaxEndpointNumber: 15,
		Cancel:            usb.CancelPipe,
	}
	if c := usb.AdmitView(
		configuration,
		caps,
		usb.Admission{
			Mode:          usb.ManagedHost,
			Speed:         info.Speed,
			Index:         0,
			ObservedValue: info.Configuration,
		},
	); c != usb.OK {
		return nil, c
	}
	file, code := createFile(
		info.Path,
		genericRead|genericWrite,
		fileShareRead|fileShareWrite,
		fileFlagOverlapped,
	)
	if file == invalidHandleValue {
		return nil, winError("CreateFileW(WinUSB device)", "Win32", code)
	}
	s := &Session{
		host:             h,
		info:             info,
		configuration:    configuration,
		configurationRaw: raw,
		file:             file,
		limits:           limits,
	}
	s.hubFile, code = createFile(
		info.identity.hubPath,
		0,
		fileShareRead|fileShareWrite,
		0,
	)
	if s.hubFile == invalidHandleValue {
		_ = closeHandle(file)
		return nil, winError("CreateFileW(USB hub)", "Win32", code)
	}
	ready := false
	defer func() {
		if !ready {
			s.cleanupUnopened()
			if s.attachment.Valid() {
				_ = h.state.Detach(s.attachment)
			}
		}
	}()
	// Reserve this observed address before Initialize can affect its interface.
	domain, err := h.busDomain(info.BusID)
	if err != nil {
		return nil, err
	}
	var stateCode usb.Code
	s.attachment, stateCode = h.state.Attach(domain, info.Address, info.Speed)
	if stateCode != usb.OK {
		return nil, stateCode
	}
	s.defaultInterface, code = initializeWinUSB(file)
	if code != 0 {
		return nil, winError("WinUsb_Initialize", "WinUSB", code)
	}
	alternate, code := getCurrentAlternate(s.defaultInterface)
	if code != 0 {
		return nil, winError(
			"WinUsb_GetCurrentAlternateSetting(default)",
			"WinUSB",
			code,
		)
	}
	desc, nativeIndex, code := findNativeAlternate(
		s.defaultInterface,
		alternate,
	)
	if code != 0 {
		return nil, winError(
			"WinUsb_QueryInterfaceSettings(default)",
			"WinUSB",
			code,
		)
	}
	if desc.AlternateSetting != alternate {
		return nil, usb.Stale
	}
	if _, ok := configuration.Interface(desc.InterfaceNumber, alternate); !ok {
		return nil, usb.Stale
	}
	if desc.NumEndpoints != configuration.EndpointCount(
		desc.InterfaceNumber,
		alternate,
	) {
		return nil, usb.Stale
	}
	s.interfaces[desc.InterfaceNumber] = managedInterface{
		handle:         s.defaultInterface,
		association:    -1,
		defaultHandle:  true,
		alternate:      alternate,
		alternateIndex: nativeIndex,
	}
	if current, probeErr := inspectDevice(info); probeErr != nil {
		return nil, probeErr
	} else if current != info {
		return nil, usb.Stale
	}
	if err = s.allocateArena(); err != nil {
		return nil, err
	}
	if stateCode = h.state.ObserveConfiguration(
		s.attachment,
		configuration.Value(),
	); stateCode != usb.OK {
		return nil, stateCode
	}
	s.Runtime = host.Runtime{State: &h.state, Pool: &s.pool, Driver: s}
	ready = true
	return s, nil
}

func firstConfigurationFromInfo(
	info DeviceInfo,
) (usb.ConfigView, []byte, error) {
	if info.identity.hubPath == "" {
		return usb.ConfigView{}, nil, usb.Stale
	}
	return firstConfiguration(
		info.identity.hubPath,
		info.identity.port,
		info.identity.device,
		info.Speed,
	)
}

func (s *Session) allocateArena() error {
	limits := s.limits
	requests := limits.Requests
	operationCount := requests
	payloadBytes := uint64(requests) * uint64(limits.TransferBytes)
	if payloadBytes == 0 || payloadBytes > 0xffffffff {
		return usb.Exhausted
	}
	s.payloadBytes = uint32(payloadBytes)
	var code uint32
	s.payload, code = virtualAlloc(uintptr(s.payloadBytes))
	if s.payload == nil {
		return winError("VirtualAlloc(payload)", "Win32", code)
	}
	s.opStride = uintptr(
		unsafe.Sizeof(winOverlapped{}),
	) + uintptr(
		limits.IsoPackets,
	)*unsafe.Sizeof(
		usbdIsoPacketDescriptor{},
	) + unsafe.Sizeof(
		uint32(0),
	)
	if s.opStride&7 != 0 {
		s.opStride = (s.opStride + 7) &^ 7
	}
	nativeBytes := uint64(
		operationCount,
	)*uint64(
		s.opStride,
	) + uint64(
		connectionMonitorBufferBytes,
	) + uint64(
		unsafe.Sizeof(uint32(0)),
	)
	if nativeBytes == 0 || nativeBytes > 0xffffffff {
		return usb.Exhausted
	}
	s.nativeBytes = uint32(nativeBytes)
	s.native, code = virtualAlloc(uintptr(s.nativeBytes))
	if s.native == nil {
		return winError("VirtualAlloc(OVERLAPPED)", "Win32", code)
	}
	s.monitorBuffer = unsafe.Add(s.native, uintptr(operationCount)*s.opStride)
	s.monitorReturned = (*uint32)(
		unsafe.Add(s.monitorBuffer, connectionMonitorBufferBytes),
	)
	s.events = make([]uintptr, operationCount)
	for n := range s.events {
		event, eventCode := createEvent()
		if event == 0 {
			return winError("CreateEventW", "Win32", eventCode)
		}
		s.events[n] = event
	}
	s.requests = make([]nativeRequest, requests)
	s.operations = make([]nativeOperation, operationCount)
	s.packetResults = make([]usb.PacketResult, requests*limits.IsoPackets)
	s.requestLengths = make([]uint32, requests*limits.IsoPackets)
	s.isochRegistrations = make([]uintptr, len(s.endpoints)*requests)
	s.waitScratch = make([]uintptr, maximumWaitObjects)
	for slot := range s.requests {
		base := unsafe.Add(s.native, uintptr(slot)*s.opStride)
		ov := (*winOverlapped)(base)
		var packets *usbdIsoPacketDescriptor
		if limits.IsoPackets != 0 {
			packets = (*usbdIsoPacketDescriptor)(
				unsafe.Add(base, unsafe.Sizeof(winOverlapped{})),
			)
		}
		transferred := (*uint32)(
			unsafe.Add(
				base, unsafe.Sizeof(winOverlapped{})+
					uintptr(
						limits.IsoPackets,
					)*unsafe.Sizeof(
						usbdIsoPacketDescriptor{},
					),
			),
		)
		s.operations[slot] = nativeOperation{
			overlapped:  ov,
			descriptor:  packets,
			transferred: transferred,
			request:     slot,
		}
	}
	units := uint64(requests)
	if c := s.pool.Init(
		make([]usb.RequestSlot, requests),
		make([]usb.CompletionRecord, requests),
		make([]usb.PacketResult, requests*limits.IsoPackets),
		uint32(units),
		uint32(payloadBytes),
	); c != usb.OK {
		return c
	}
	return nil
}

func (s *Session) cleanupUnopened() {
	for i := range s.events {
		if s.events[i] != 0 {
			_ = closeHandle(s.events[i])
			s.events[i] = 0
		}
	}
	for i := range s.interfaces {
		if x := s.interfaces[i]; x.handle != 0 && !x.defaultHandle {
			_ = freeWinUSB(x.handle)
			s.interfaces[i].handle = 0
		}
	}
	if s.defaultInterface != 0 {
		_ = freeWinUSB(s.defaultInterface)
		s.defaultInterface = 0
	}
	if s.file != 0 && s.file != invalidHandleValue {
		_ = closeHandle(s.file)
		s.file = 0
	}
	if s.hubFile != 0 && s.hubFile != invalidHandleValue {
		_ = closeHandle(s.hubFile)
		s.hubFile = 0
	}
	if s.native != nil {
		_ = virtualFree(s.native)
		s.native = nil
	}
	if s.payload != nil {
		_ = virtualFree(s.payload)
		s.payload = nil
	}
}

func (s *Session) Info() DeviceInfo              { return s.info }
func (s *Session) Attachment() usb.AttachmentID  { return s.attachment }
func (s *Session) Configuration() usb.ConfigView { return s.configuration }
func (s *Session) Pool() *usb.Pool               { return &s.pool }
func (s *Session) LastNativeError() uint32       { return s.last }

// PowerSupport describes WinUSB's default-interface device idle policy. It
// does not promise that system or INF policy will permit physical suspend.
func (s *Session) PowerSupport() host.PowerCapabilities {
	available := pWinUsbGetPowerPolicy.Find() == nil &&
		pWinUsbSetPowerPolicy.Find() == nil
	return powerCapabilities(available)
}

// GetPowerPolicy reads WinUSB's device-idle policy on the default interface
// returned by WinUsb_Initialize.
func (s *Session) GetPowerPolicy() (PowerPolicy, error) {
	if err := s.usable(); err != nil {
		return PowerPolicy{}, err
	}
	s.last = 0
	if pWinUsbGetPowerPolicy.Find() != nil {
		return PowerPolicy{}, usb.Unsupported
	}

	var autoSuspend uint8
	autoLength := uint32(unsafe.Sizeof(autoSuspend))
	ok, code := getPowerPolicy(
		s.defaultInterface,
		policyAutoSuspend,
		&autoLength,
		unsafe.Pointer(&autoSuspend),
	)
	if !ok {
		if code == 0 {
			code = errorInvalidData
		}
		s.last = code
		return PowerPolicy{}, winError(
			"WinUsb_GetPowerPolicy(AUTO_SUSPEND)",
			"WinUSB",
			code,
		)
	}
	if autoLength != uint32(unsafe.Sizeof(autoSuspend)) {
		code = errorInvalidData
		s.last = code
		return PowerPolicy{}, winError(
			"WinUsb_GetPowerPolicy(AUTO_SUSPEND length)",
			"WinUSB",
			code,
		)
	}

	var delay uint32
	delayLength := uint32(unsafe.Sizeof(delay))
	ok, code = getPowerPolicy(
		s.defaultInterface,
		policySuspendDelay,
		&delayLength,
		unsafe.Pointer(&delay),
	)
	if !ok {
		if code == 0 {
			code = errorInvalidData
		}
		s.last = code
		return PowerPolicy{}, winError(
			"WinUsb_GetPowerPolicy(SUSPEND_DELAY)",
			"WinUSB",
			code,
		)
	}
	if delayLength != uint32(unsafe.Sizeof(delay)) {
		code = errorInvalidData
		s.last = code
		return PowerPolicy{}, winError(
			"WinUsb_GetPowerPolicy(SUSPEND_DELAY length)",
			"WinUSB",
			code,
		)
	}
	return PowerPolicy{
		AutoSuspend:              autoSuspend != 0,
		SuspendDelayMilliseconds: delay,
	}, nil
}

// SetPowerPolicy updates the WinUSB device-idle policy on its default interface
// and verifies both values by reading them back. The two native updates are not
// atomic; a native failure can leave the first policy changed.
func (s *Session) SetPowerPolicy(policy PowerPolicy) error {
	if err := s.usable(); err != nil {
		return err
	}
	s.last = 0
	if pWinUsbGetPowerPolicy.Find() != nil ||
		pWinUsbSetPowerPolicy.Find() != nil {
		return usb.Unsupported
	}

	delay := policy.SuspendDelayMilliseconds
	if ok, code := setPowerPolicy(
		s.defaultInterface,
		policySuspendDelay,
		uint32(unsafe.Sizeof(delay)),
		unsafe.Pointer(&delay),
	); !ok {
		if code == 0 {
			code = errorInvalidData
		}
		s.last = code
		return winError("WinUsb_SetPowerPolicy(SUSPEND_DELAY)", "WinUSB", code)
	}

	autoSuspend := uint8(0)
	if policy.AutoSuspend {
		autoSuspend = 1
	}
	if ok, code := setPowerPolicy(
		s.defaultInterface,
		policyAutoSuspend,
		uint32(unsafe.Sizeof(autoSuspend)),
		unsafe.Pointer(&autoSuspend),
	); !ok {
		if code == 0 {
			code = errorInvalidData
		}
		s.last = code
		return winError("WinUsb_SetPowerPolicy(AUTO_SUSPEND)", "WinUSB", code)
	}

	actual, err := s.GetPowerPolicy()
	if err != nil {
		return err
	}
	if actual != policy {
		s.last = errorInvalidData
		return winError(
			"WinUsb_GetPowerPolicy(read-back)",
			"WinUSB",
			errorInvalidData,
		)
	}
	return nil
}

func (s *Session) usable() error {
	if s == nil || s.closed || s.closing || s.poisoned {
		return usb.InvalidState
	}
	if s.disconnected {
		return usb.Disconnected
	}
	return nil
}

func endpointIndex(
	address usb.EndpointAddress,
) int {
	return int(address&15) | int(address&0x80)>>3
}

func (s *Session) interfaceHandle(number uint8) (uintptr, error) {
	if iface := s.interfaces[number]; iface.handle != 0 {
		return iface.handle, nil
	}
	if s.defaultInterface == 0 {
		return 0, usb.InvalidState
	}
	for association := range 256 {
		handle, code := getAssociatedInterface(
			s.defaultInterface,
			byte(association),
		)
		if code != 0 {
			if code == errorNoMoreItems || code == errorNotFound {
				break
			}
			return 0, winError("WinUsb_GetAssociatedInterface", "WinUSB", code)
		}
		alternate, code := getCurrentAlternate(handle)
		if code != 0 {
			_ = freeWinUSB(handle)
			return 0, winError(
				"WinUsb_GetCurrentAlternateSetting(associated)",
				"WinUSB",
				code,
			)
		}
		desc, nativeIndex, code := findNativeAlternate(handle, alternate)
		if code != 0 {
			_ = freeWinUSB(handle)
			return 0, winError(
				"WinUsb_QueryInterfaceSettings(associated)",
				"WinUSB",
				code,
			)
		}
		if desc.AlternateSetting != alternate {
			_ = freeWinUSB(handle)
			return 0, usb.Stale
		}
		if _, ok := s.configuration.Interface(
			desc.InterfaceNumber,
			alternate,
		); !ok ||
			desc.NumEndpoints != s.configuration.EndpointCount(
				desc.InterfaceNumber,
				alternate,
			) {
			_ = freeWinUSB(handle)
			return 0, usb.Stale
		}
		if desc.InterfaceNumber == number {
			s.interfaces[number] = managedInterface{
				handle:         handle,
				association:    int16(association),
				alternate:      alternate,
				alternateIndex: nativeIndex,
			}
			return handle, nil
		}
		if code := freeWinUSB(handle); code != 0 {
			return 0, winError(
				"WinUsb_Free(unclaimed associated interface)",
				"WinUSB",
				code,
			)
		}
	}
	return 0, usb.Unsupported
}

func (s *Session) ClaimInterface(number uint8) (host.Claim, error) {
	if err := s.usable(); err != nil {
		return host.Claim{}, err
	}
	if s.configuration.Value() == 0 {
		return host.Claim{}, usb.InvalidState
	}
	if s.interfaces[number].claimed || s.controlPending() {
		return host.Claim{}, usb.Busy
	}
	if s.configuration.InterfaceCount(number) == 0 {
		return host.Claim{}, usb.Malformed
	}
	handle, err := s.interfaceHandle(number)
	if err != nil {
		return host.Claim{}, err
	}
	alternate, code := getCurrentAlternate(handle)
	if code != 0 {
		s.last = code
		return host.Claim{}, winError(
			"WinUsb_GetCurrentAlternateSetting",
			"WinUSB",
			code,
		)
	}
	desc, nativeIndex, code := findNativeAlternate(handle, alternate)
	if code != 0 {
		s.last = code
		return host.Claim{}, winError(
			"WinUsb_QueryInterfaceSettings",
			"WinUSB",
			code,
		)
	}
	if desc.InterfaceNumber != number || desc.AlternateSetting != alternate ||
		desc.NumEndpoints != s.configuration.EndpointCount(number, alternate) {
		return host.Claim{}, usb.Stale
	}
	claim, c := s.host.state.ObserveClaim(
		s.attachment,
		s.configuration,
		number,
		alternate,
	)
	if c != usb.OK {
		return host.Claim{}, c
	}
	x := s.interfaces[number]
	x.claimed, x.claim, x.alternate, x.alternateIndex = true, claim, alternate, nativeIndex
	s.interfaces[number] = x
	return claim, nil
}

func (s *Session) claimNumber(claim host.Claim) (uint8, error) {
	for number := range s.interfaces {
		if s.interfaces[number].claimed && s.interfaces[number].claim == claim {
			return uint8(number), nil
		}
	}
	return 0, usb.Stale
}

func (s *Session) interfacePending(number uint8) bool {
	for i := range s.requests {
		if s.requests[i].active &&
			(s.requests[i].control || s.requests[i].interfaceNumber == number) {
			return true
		}
	}
	return false
}

func (s *Session) controlPending() bool {
	for i := range s.requests {
		if s.requests[i].active && s.requests[i].control {
			return true
		}
	}
	return false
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
	for i := range s.endpoints {
		ep := &s.endpoints[i]
		if !ep.id.Valid() || ep.interfaceNumber != number {
			continue
		}
		if code := s.unregisterIsochSlots(ep); code != 0 {
			s.last = code
			return winError("WinUsb_UnregisterIsochBuffer", "WinUSB", code)
		}
	}
	x := s.interfaces[number]
	if !x.defaultHandle {
		if code := freeWinUSB(x.handle); code != 0 {
			s.last = code
			return winError("WinUsb_Free(associated interface)", "WinUSB", code)
		}
		x.handle = 0
	}
	if c := s.host.state.ReleaseClaim(claim); c != usb.OK {
		s.poisoned = true
		return c
	}
	for i := range s.endpoints {
		if s.endpoints[i].id.Valid() &&
			s.endpoints[i].interfaceNumber == number {
			s.endpoints[i] = endpoint{}
		}
	}
	x.claimed, x.claim = false, host.Claim{}
	s.interfaces[number] = x
	return nil
}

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
	if s.interfaces[number].alternate == alternate {
		return claim, nil
	}
	for i := range s.endpoints {
		ep := &s.endpoints[i]
		if ep.id.Valid() && ep.interfaceNumber == number {
			if code := s.unregisterIsochSlots(ep); code != 0 {
				s.last = code
				return host.Claim{}, winError(
					"WinUsb_UnregisterIsochBuffer",
					"WinUSB",
					code,
				)
			}
		}
	}
	handle := s.interfaces[number].handle
	if code := setCurrentAlternate(handle, alternate); code != 0 {
		s.last = code
		if !s.restoreIsochRegistrations(number) {
			s.poisoned = true
		}
		return host.Claim{}, winError(
			"WinUsb_SetCurrentAlternateSetting",
			"WinUSB",
			code,
		)
	}
	observed, code := getCurrentAlternate(handle)
	if code != 0 || observed != alternate {
		s.poisoned = true
		s.pool.StopAccepting()
		if code != 0 {
			s.last = code
			return host.Claim{}, winError(
				"WinUsb_GetCurrentAlternateSetting(confirm)",
				"WinUSB",
				code,
			)
		}
		return host.Claim{}, usb.Stale
	}
	desc, nativeIndex, queryCode := findNativeAlternate(handle, observed)
	if queryCode != 0 || desc.InterfaceNumber != number ||
		desc.NumEndpoints != s.configuration.EndpointCount(number, observed) {
		s.poisoned = true
		s.pool.StopAccepting()
		if queryCode != 0 {
			s.last = queryCode
			return host.Claim{}, winError(
				"WinUsb_QueryInterfaceSettings(confirm)",
				"WinUSB",
				queryCode,
			)
		}
		return host.Claim{}, usb.Stale
	}
	updated, c := s.host.state.ObserveAlternate(
		claim,
		s.configuration,
		observed,
	)
	if c != usb.OK {
		s.poisoned = true
		s.pool.StopAccepting()
		return host.Claim{}, c
	}
	x := s.interfaces[number]
	x.claim, x.alternate, x.alternateIndex = updated, observed, nativeIndex
	s.interfaces[number] = x
	for i := range s.endpoints {
		if s.endpoints[i].id.Valid() &&
			s.endpoints[i].interfaceNumber == number {
			s.endpoints[i] = endpoint{}
		}
	}
	return updated, nil
}

func (s *Session) registerIsochSlots(ep *endpoint) bool {
	for slot := range ep.isochRegistrations {
		if ep.isochRegistrations[slot] != 0 {
			continue
		}
		registration, code := registerIsoch(
			ep.interfaceHandle,
			ep.pipeID,
			uintptr(unsafe.Add(s.payload, slot*s.limits.TransferBytes)),
			uint32(s.limits.TransferBytes),
		)
		if code != 0 {
			s.last = code
			return false
		}
		ep.isochRegistrations[slot] = registration
	}
	return true
}

func (s *Session) unregisterIsochSlots(ep *endpoint) uint32 {
	for slot, registration := range ep.isochRegistrations {
		if registration == 0 {
			continue
		}
		if code := unregisterIsoch(registration); code != 0 {
			return code
		}
		ep.isochRegistrations[slot] = 0
	}
	return 0
}

func (s *Session) restoreIsochRegistrations(number uint8) bool {
	for i := range s.endpoints {
		ep := &s.endpoints[i]
		if !ep.id.Valid() || ep.interfaceNumber != number ||
			len(ep.isochRegistrations) == 0 {
			continue
		}
		if !s.registerIsochSlots(ep) {
			return false
		}
	}
	return true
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
	if !address.Valid() || address.Number() == 0 {
		return usb.EndpointID{}, usb.Malformed
	}
	index := endpointIndex(address)
	if s.endpoints[index].id.Valid() {
		return usb.EndpointID{}, usb.Busy
	}
	var descriptor usb.EndpointDescriptor
	var pipeIndex byte
	found := false
	for n := range s.configuration.EndpointCount(number, s.interfaces[number].alternate) {
		item, ok := s.configuration.Endpoint(
			number,
			s.interfaces[number].alternate,
			uint8(n),
		)
		if ok && item.Address == address {
			descriptor, pipeIndex, found = item, uint8(n), true
			break
		}
	}
	if !found {
		return usb.EndpointID{}, usb.Malformed
	}
	handle := s.interfaces[number].handle
	info, code := queryPipe(
		handle,
		s.interfaces[number].alternateIndex,
		pipeIndex,
	)
	if code != 0 {
		s.last = code
		return usb.EndpointID{}, winError("WinUsb_QueryPipe", "WinUSB", code)
	}
	if info.PipeID != uint8(address) ||
		!pipeTypeMatches(info.PipeType, descriptor.TransferType()) ||
		info.MaximumPacketSize != descriptor.MaxPacketSize&0x07ff {
		return usb.EndpointID{}, usb.Stale
	}
	maxInterval := uint32(
		descriptor.MaxPacketSize&0x07ff,
	) * uint32(
		1+(descriptor.MaxPacketSize>>11&3),
	)
	if descriptor.TransferType() == usb.Isochronous {
		if !isochAvailable() {
			return usb.EndpointID{}, usb.Unsupported
		}
		pipeEx, exCode := queryPipeEx(
			handle,
			s.interfaces[number].alternateIndex,
			pipeIndex,
		)
		if exCode != 0 {
			s.last = exCode
			return usb.EndpointID{}, winError(
				"WinUsb_QueryPipeEx(isochronous)",
				"WinUSB",
				exCode,
			)
		}
		if pipeEx.PipeID != uint8(address) ||
			pipeEx.PipeType != info.PipeType ||
			pipeEx.MaximumPacketSize != info.MaximumPacketSize ||
			pipeEx.MaximumBytesPerInterval != maxInterval {
			return usb.EndpointID{}, usb.Stale
		}
	}
	id, c := s.host.state.Bind(claim, s.configuration, address)
	if c != usb.OK {
		return usb.EndpointID{}, c
	}
	ep := endpoint{
		id:                      id,
		claim:                   claim,
		descriptor:              descriptor,
		interfaceNumber:         number,
		interfaceHandle:         handle,
		pipeID:                  info.PipeID,
		maximumBytesPerInterval: maxInterval,
	}
	if descriptor.TransferType() == usb.Isochronous &&
		address.Direction() == usb.In {
		ep.isochRegistrations = s.isochRegistrations[index*s.limits.Requests : (index+1)*s.limits.Requests]
	}
	s.endpoints[index] = ep
	if len(ep.isochRegistrations) != 0 &&
		!s.registerIsochSlots(&s.endpoints[index]) {
		s.poisoned = true
		s.pool.StopAccepting()
		return usb.EndpointID{}, winError(
			"WinUsb_RegisterIsochBuffer",
			"WinUSB",
			s.last,
		)
	}
	return id, nil
}

func pipeTypeMatches(native uint32, transfer usb.TransferType) bool {
	switch transfer {
	case usb.Isochronous:
		return native == 1
	case usb.Bulk:
		return native == 2
	case usb.Interrupt:
		return native == 3
	default:
		return false
	}
}

func (s *Session) endpoint(id usb.EndpointID) (*endpoint, usb.Code) {
	if !id.Valid() || id.Address.Number() == 0 ||
		id.Attachment != s.attachment {
		return nil, usb.Stale
	}
	ep := &s.endpoints[endpointIndex(id.Address)]
	if ep.id != id {
		return nil, usb.Stale
	}
	if c := s.host.state.ValidateEndpoint(id); c != usb.OK {
		return nil, c
	}
	return ep, usb.OK
}

func (s *Session) Poll() (int, error) {
	if s == nil || s.closed {
		return 0, usb.InvalidState
	}
	if !s.disconnected && !s.closing {
		connected, err := s.checkConnection()
		if err == usb.Disconnected || (err == nil && !connected) {
			s.markDisconnected()
		} else if err != nil {
			return 0, err
		}
	}
	completed, fault := 0, usb.Code(usb.OK)
	for i := range s.operations {
		op := &s.operations[i]
		if !op.active {
			continue
		}
		*op.transferred = 0
		// WinUsb_GetOverlappedResult requires the default interface handle
		// returned by WinUsb_Initialize, even for associated-interface I/O.
		ok, code := getOverlappedResult(
			s.defaultInterface,
			op.overlapped,
			op.transferred,
		)
		transferred := *op.transferred
		if !ok && (code == errorIOIncomplete || code == errorIOPending) {
			continue
		}
		if !ok &&
			(code == 0 || code == errorInvalidHandle || code == errorInvalidParameter) {
			s.last = code
			s.poisoned = true
			s.pool.StopAccepting()
			return completed, usb.AdapterFault
		}
		if c := s.completeOperation(
			op,
			ok,
			transferred,
			code,
		); c != usb.OK &&
			fault == usb.OK {
			fault = c
		}
		completed++
	}

	if fault != usb.OK {
		return completed, fault
	}
	if s.pending == 0 && s.disconnected {
		return completed, usb.Disconnected
	}
	return completed, nil
}

func (s *Session) checkConnection() (bool, error) {
	if s.hubFile == 0 || s.monitorBuffer == nil || s.monitorReturned == nil {
		return false, usb.InvalidState
	}
	buffer := unsafe.Slice(
		(*byte)(s.monitorBuffer),
		connectionMonitorBufferBytes,
	)
	clear(buffer)
	binary.LittleEndian.PutUint32(buffer[:4], s.info.identity.port)
	var code uint32
	code = deviceIoControl(
		s.hubFile,
		ioctlUSBGetNodeConnection,
		s.monitorBuffer,
		s.monitorBuffer,
		hubConnectionHeaderBytes,
		connectionMonitorBufferBytes,
		s.monitorReturned,
	)
	if code != 0 {
		err := winError(
			"IOCTL_USB_GET_NODE_CONNECTION_INFORMATION_EX",
			"Win32",
			code,
		)
		if isGone(err) {
			return false, usb.Disconnected
		}
		return false, err
	}
	if *s.monitorReturned > uint32(len(buffer)) {
		return false, usb.AdapterFault
	}
	info, decodeCode := decodeHubConnection(buffer[:*s.monitorReturned])
	if decodeCode != usb.OK {
		return false, decodeCode
	}
	if info.ConnectionStatus != connectionConnected {
		return false, usb.Disconnected
	}
	if info.ConnectionIndex != s.info.identity.port ||
		info.DeviceAddress != uint16(s.info.Address) ||
		info.CurrentConfigurationValue != s.info.Configuration {
		return false, usb.Disconnected
	}
	speed, err := usbSpeed(info.Speed)
	if err != nil {
		return false, err
	}
	if speed != s.info.Speed ||
		info.DeviceDescriptor != s.info.identity.device {
		return false, usb.Disconnected
	}

	return true, nil
}

func (s *Session) completeOperation(
	op *nativeOperation,
	ok bool,
	transferred, nativeError uint32,
) usb.Code {
	if op.request < 0 || op.request >= len(s.requests) {
		return usb.AdapterFault
	}
	r := &s.requests[op.request]
	if !r.active || op.interfaceHandle == 0 {
		return usb.AdapterFault
	}
	result := usb.Result{}
	if !ok {
		result.Status, result.Cause = win32Code(nativeError), int64(nativeError)
	}
	payload := unsafe.Add(s.payload, op.request*s.limits.TransferBytes)
	if r.transferType == usb.Isochronous {
		if r.direction != usb.In || r.packetCount < 1 ||
			r.packetCount > s.limits.IsoPackets ||
			op.descriptor == nil {
			return usb.AdapterFault
		}
		start := op.request * s.limits.IsoPackets
		var code usb.Code
		result, code = collectIsoPackets(
			r.buffer,
			unsafe.Slice((*byte)(payload), len(r.buffer)),
			unsafe.Slice(op.descriptor, r.packetCount),
			s.requestLengths[start:start+r.packetCount],
			s.packetResults[start:start+r.packetCount],
			result,
		)
		if code != usb.OK {
			return code
		}
	} else {
		n := int(transferred)
		if n > len(r.buffer) {
			n, result.Status, result.Cause = 0, usb.AdapterFault, int64(
				errorInvalidData,
			)
		}
		if r.direction == usb.In && n > 0 {
			copy(
				r.buffer[:n],
				unsafe.Slice((*byte)(payload), n),
			)
		}
		result.Bytes = n
	}
	if result.Status == usb.AdapterFault {
		s.poisoned = true
		s.pool.StopAccepting()
	}
	if code := s.pool.Record(r.token, result); code != usb.OK {
		return code
	}
	if code := s.pool.Retire(r.token); code != usb.OK {
		return code
	}
	op.active = false
	s.pending--
	*r = nativeRequest{}
	return usb.OK
}

func (s *Session) Wait(timeout time.Duration) (int, error) {
	n, err := s.Poll()
	if n != 0 || err != nil || timeout == 0 || s.pending == 0 {
		return n, err
	}
	deadline := time.Time{}
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	for {
		count, last := 0, s.waitCursor
		for step := range len(s.operations) {
			index := (s.waitCursor + step) % len(s.operations)
			if !s.operations[index].active {
				continue
			}
			s.waitScratch[count] = s.events[index]
			count++
			last = index + 1
			if count == len(s.waitScratch) {
				break
			}
		}
		if count == 0 {
			return n, usb.AdapterFault
		}
		s.waitCursor = last % len(s.operations)
		waitMS := uint32(100)
		if !deadline.IsZero() {
			left := time.Until(deadline)
			if left <= 0 {
				return n, nil
			}
			ms := uint64(left / time.Millisecond)
			if left%time.Millisecond != 0 {
				ms++
			}
			if ms < uint64(waitMS) {
				waitMS = uint32(ms)
			}
		}
		_, waitCode := waitHandles(s.waitScratch[:count], waitMS)
		if waitCode != 0 && waitCode != waitTimeout {
			return n, winError("WaitForMultipleObjects", "Win32", waitCode)
		}
		more, pollErr := s.Poll()
		n += more
		if more != 0 || pollErr != nil {
			return n, pollErr
		}
		if !deadline.IsZero() && time.Until(deadline) <= 0 {
			return n, nil
		}
	}
}

func (s *Session) markDisconnected() {
	if s.disconnected {
		return
	}
	s.disconnected = true
	s.pool.StopAccepting()
	if !s.detached && s.attachment.Valid() {
		_ = s.host.state.Detach(s.attachment)
		s.detached = true
	}
	_ = s.cancelAll()
}

// Close stops admission, cancels and drains accepted native work, then releases
// registrations, WinUSB handles, events, and VirtualAlloc arenas. Pool results
// not consumed before Close remain available for Take or Release afterward.
func (s *Session) Close() error {
	if s == nil || s.closed {
		return nil
	}
	s.closing = true
	s.pool.StopAccepting()
	for i := range s.requests {
		if s.requests[i].active {
			if code := s.pool.Cancel(s.requests[i].token); code != usb.OK {
				return code
			}
		}
	}
	if err := s.cancelAll(); err != nil {
		return err
	}
	for s.pending > 0 {
		_, err := s.Wait(-1)
		if err != nil && (err != usb.Disconnected || s.pending != 0) {
			return err
		}
	}
	for i := range s.endpoints {
		ep := &s.endpoints[i]
		if code := s.unregisterIsochSlots(ep); code != 0 {
			s.last = code
			return winError(
				"WinUsb_UnregisterIsochBuffer(close)",
				"WinUSB",
				code,
			)
		}
	}
	for i := range s.interfaces {
		x := &s.interfaces[i]
		if x.handle != 0 && !x.defaultHandle {
			if code := freeWinUSB(x.handle); code != 0 {
				s.last = code
				return winError(
					"WinUsb_Free(associated interface)",
					"WinUSB",
					code,
				)
			}
			x.handle = 0
		}
	}
	if s.defaultInterface != 0 {
		if code := freeWinUSB(s.defaultInterface); code != 0 {
			s.last = code
			return winError("WinUsb_Free(default interface)", "WinUSB", code)
		}
		s.defaultInterface = 0
	}
	if s.file != 0 && s.file != invalidHandleValue {
		if code := closeHandle(s.file); code != 0 {
			s.last = code
			return winError("CloseHandle(device)", "Win32", code)
		}
		s.file = 0
	}
	if s.hubFile != 0 && s.hubFile != invalidHandleValue {
		if code := closeHandle(s.hubFile); code != 0 {
			s.last = code
			return winError("CloseHandle(hub)", "Win32", code)
		}
		s.hubFile = 0
	}
	for i := range s.events {
		if s.events[i] != 0 {
			if code := closeHandle(s.events[i]); code != 0 {
				s.last = code
				return winError("CloseHandle(event)", "Win32", code)
			}
			s.events[i] = 0
		}
	}
	if s.native != nil {
		if code := virtualFree(s.native); code != 0 {
			s.last = code
			return winError("VirtualFree(OVERLAPPED)", "Win32", code)
		}
		s.native = nil
	}
	if s.payload != nil {
		if code := virtualFree(s.payload); code != 0 {
			s.last = code
			return winError("VirtualFree(payload)", "Win32", code)
		}
		s.payload = nil
	}
	if !s.detached && s.attachment.Valid() {
		_ = s.host.state.Detach(s.attachment)
		s.detached = true
	}
	s.closed = true
	return nil
}
