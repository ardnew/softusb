//go:build js && wasm

package webusb

import (
	"errors"
	"syscall/js"

	"github.com/ardnew/softusb/adapters/webusb/internal"
	"github.com/ardnew/softusb/host"
	"github.com/ardnew/softusb/usb"
)

type transferCallback struct {
	resolve       js.Func
	reject        js.Func
	active        bool
	token         usb.Token
	endpoint      usb.EndpointID
	buffer        []byte
	packets       int
	packetResults []usb.PacketResult
	bytes         int
	status        usb.Code
	cause         int64
}

type Session struct {
	owner         *Host
	id            DeviceID
	attachment    usb.AttachmentID
	device        js.Value
	config        usb.ConfigView
	pool          usb.Pool
	runtime       host.Runtime
	events        *internal.EventQueue
	slots         []transferCallback
	claims        map[host.Claim]uint8
	maxIsoPackets int
	closed        bool
}

func newSession(owner *Host, id DeviceID, attachment usb.AttachmentID, dev js.Value, config usb.ConfigView, opts SessionOptions) (*Session, error) {
	if owner == nil || !dev.Truthy() || opts.MaxTransfers < 1 || opts.MaxIsoPackets < 0 {
		return nil, errors.New("webusb: invalid session options or device")
	}
	s := &Session{owner: owner, id: id, attachment: attachment, device: dev, config: config, maxIsoPackets: opts.MaxIsoPackets, slots: make([]transferCallback, opts.MaxTransfers), claims: make(map[host.Claim]uint8)}
	if c := s.pool.Init(make([]usb.RequestSlot, opts.MaxTransfers), make([]usb.CompletionRecord, opts.MaxTransfers), make([]usb.PacketResult, opts.MaxTransfers*opts.MaxIsoPackets), maxNativeUnits(opts.MaxTransfers, opts.MaxIsoPackets), maxPayload(opts.MaxTransfers)); c != usb.OK {
		return nil, codeError(c)
	}
	s.events = internal.NewEventQueue(opts.MaxTransfers)
	s.runtime = host.Runtime{State: &owner.state, Pool: &s.pool, Driver: s}
	return s, nil
}

func maxNativeUnits(transfers, isoPackets int) uint32 {
	per := uint64(1 + isoPackets)
	total := uint64(transfers) * per
	if total > uint64(^uint32(0)) {
		return ^uint32(0)
	}
	return uint32(total)
}

func maxPayload(n int) uint32 {
	if uint64(n) > uint64(^uint32(0))/65536 {
		return ^uint32(0)
	}
	return uint32(n * 65536)
}
func (s *Session) Runtime() *host.Runtime                    { return &s.runtime }
func (s *Session) Attachment() usb.AttachmentID              { return s.attachment }
func (s *Session) Speed() usb.Speed                          { return s.config.Speed() }
func (s *Session) ConfigValue() uint8                        { return s.config.Value() }
func (s *Session) PowerCapabilities() host.PowerCapabilities { return internal.PowerSupport() }

func (s *Session) PeriodicCapabilities() host.PeriodicCapabilities { return internal.PeriodicSupport() }

func (s *Session) ClaimInterface(number uint8) (host.Claim, error) {
	if s.closed {
		return host.Claim{}, codeError(usb.InvalidState)
	}
	if err := invokePromise(s.device.Call("claimInterface", int(number))); err != nil {
		return host.Claim{}, err
	}
	claim, c := s.owner.state.ObserveClaim(s.attachment, s.config, number, 0)
	if c != usb.OK {
		return host.Claim{}, codeError(c)
	}
	s.claims[claim] = number
	return claim, nil
}

func (s *Session) ReleaseInterface(claim host.Claim) error {
	if s.closed {
		return codeError(usb.InvalidState)
	}
	number, ok := s.claims[claim]
	if !ok {
		return codeError(usb.Stale)
	}
	if err := invokePromise(s.device.Call("releaseInterface", int(number))); err != nil {
		return err
	}
	if c := s.owner.state.ReleaseClaim(claim); c != usb.OK {
		return codeError(c)
	}
	delete(s.claims, claim)
	return nil
}

func (s *Session) SelectAlternate(claim host.Claim, alternate uint8) (host.Claim, error) {
	if s.closed {
		return host.Claim{}, codeError(usb.InvalidState)
	}
	number, ok := s.claims[claim]
	if !ok {
		return host.Claim{}, codeError(usb.Stale)
	}
	if err := invokePromise(s.device.Call("selectAlternateInterface", int(number), int(alternate))); err != nil {
		return host.Claim{}, err
	}
	next, c := s.owner.state.ObserveAlternate(claim, s.config, alternate)
	if c != usb.OK {
		return host.Claim{}, codeError(c)
	}
	delete(s.claims, claim)
	s.claims[next] = number
	return next, nil
}

func (s *Session) BindEndpoint(claim host.Claim, address usb.EndpointAddress) (usb.EndpointID, error) {
	id, c := s.owner.state.Bind(claim, s.config, address)
	if c != usb.OK {
		return usb.EndpointID{}, codeError(c)
	}
	return id, nil
}

func (s *Session) Control(setup usb.Setup, data []byte) (int, usb.Code, error) {
	if s.closed {
		return 0, usb.InvalidState, nil
	}
	req := toControlSetup(setup)
	if setup.RequestType&0x80 != 0 {
		length := int(setup.Length)
		if length == 0 || length > len(data) {
			length = len(data)
		}
		result, err := invokeTransfer(s.device.Call("controlTransferIn", req, length))
		if err != nil {
			return 0, usb.IOFailure, err
		}
		code, _ := internal.TransferStatus(result.Get("status").String())
		if code != usb.OK {
			return 0, code, nil
		}
		return dataViewToBytes(data[:length], result.Get("data")), usb.OK, nil
	}
	var promise js.Value
	if len(data) > 0 {
		promise = s.device.Call("controlTransferOut", req, bytesToJS(data))
	} else {
		promise = s.device.Call("controlTransferOut", req)
	}
	result, err := invokeTransfer(promise)
	if err != nil {
		return 0, usb.IOFailure, err
	}
	code, _ := internal.TransferStatus(result.Get("status").String())
	if code != usb.OK {
		return 0, code, nil
	}
	return result.Get("bytesWritten").Int(), usb.OK, nil
}

func (s *Session) Drain() int {
	n := 0
	for {
		event, ok := s.events.Pop()
		if !ok {
			return n
		}
		if int(event.NativeSlot) >= len(s.slots) {
			continue
		}
		cb := &s.slots[event.NativeSlot]
		if !cb.active || cb.token.Slot != event.PoolSlot || cb.token.Generation != event.Generation {
			continue
		}
		s.pool.Record(cb.token, usb.Result{Bytes: cb.bytes, Status: cb.status, Cause: cb.cause, Packets: cb.packetResults})
		s.pool.Retire(cb.token)
		if cb.resolve.Value.Type() == js.TypeFunction {
			cb.resolve.Release()
		}
		if cb.reject.Value.Type() == js.TypeFunction {
			cb.reject.Release()
		}
		cb.active = false
		cb.buffer = nil
		cb.packetResults = nil
		n++
	}
}

func (s *Session) Wait() usb.Code {
	if s.events == nil {
		return usb.InvalidState
	}
	event := s.events.WaitPop()
	s.events.Push(event)
	s.Drain()
	return usb.OK
}

func (s *Session) Close() error {
	if s.closed {
		return nil
	}
	s.Drain()
	for i := range s.slots {
		if s.slots[i].active {
			return codeError(usb.Busy)
		}
		if s.slots[i].resolve.Value.Type() == js.TypeFunction {
			s.slots[i].resolve.Release()
		}
		if s.slots[i].reject.Value.Type() == js.TypeFunction {
			s.slots[i].reject.Release()
		}
	}
	s.pool.StopAccepting()
	err := invokePromise(s.device.Call("close"))
	s.closed = true
	s.owner.removeSession(s.id, s.attachment)
	return err
}

func invokePromise(v js.Value) error {
	_, err := awaitPromise(v)
	return err
}

func invokeTransfer(v js.Value) (js.Value, error) { return awaitPromise(v) }

func codeError(c usb.Code) error { return errors.New("webusb: USB operation failed") }
