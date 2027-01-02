//go:build js && wasm

package webusb

import (
	"syscall/js"

	"github.com/ardnew/softusb/adapters/webusb/internal"
	"github.com/ardnew/softusb/host"
	"github.com/ardnew/softusb/usb"
)

var _ host.Driver = (*Session)(nil)

func (s *Session) NativeUnits(endpoint usb.EndpointID, bytes, packets int) (uint32, usb.Code) {
	if s.closed || bytes < 0 || packets < 0 {
		return 0, usb.InvalidState
	}
	if _, c := s.owner.state.EndpointDescriptor(endpoint); c != usb.OK {
		return 0, c
	}
	if packets > s.maxIsoPackets {
		return 0, usb.Exhausted
	}
	units := 1
	if packets > 0 {
		units += packets
	}
	if uint64(units) > uint64(^uint32(0)) {
		return 0, usb.Exhausted
	}
	return uint32(units), usb.OK
}

func (s *Session) Submit(token usb.Token, endpoint usb.EndpointID, buffer []byte, packets int) usb.Code {
	if s.closed || int(token.Slot) >= len(s.slots) {
		return usb.InvalidState
	}
	cb := &s.slots[token.Slot]
	if cb.active {
		return usb.Busy
	}
	desc, c := s.owner.state.EndpointDescriptor(endpoint)
	if c != usb.OK {
		return c
	}
	cb.active, cb.token, cb.endpoint, cb.buffer, cb.packets = true, token, endpoint, buffer, packets
	cb.resolve = js.FuncOf(func(this js.Value, args []js.Value) any {
		if len(args) == 0 {
			s.finish(token.Slot, usb.IOFailure, internal.CauseUnknown, 0, nil)
			return nil
		}
		result := args[0]
		var status usb.Code
		var cause int64
		var packetsResult []usb.PacketResult
		bytes := 0
		if packets > 0 {
			status = usb.OK
			packetsResult = readIsoPackets(result, packets, endpoint.Address.Direction() == usb.In)
			if endpoint.Address.Direction() == usb.In {
				data := result.Get("data")
				if data.Truthy() {
					bytes = dataViewToBytes(buffer, data)
					if data.Get("byteLength").Int() > len(buffer) {
						status, cause = usb.Malformed, internal.CauseBabble
					}
				}
			} else {
				for _, p := range packetsResult {
					bytes += p.Bytes
				}
			}
		} else {
			status, cause = internal.TransferStatus(result.Get("status").String())
			if endpoint.Address.Direction() == usb.In {
				data := result.Get("data")
				if data.Truthy() {
					bytes = dataViewToBytes(buffer, data)
					if data.Get("byteLength").Int() > len(buffer) {
						status, cause = usb.Malformed, internal.CauseBabble
					}
				}
			} else {
				bytes = result.Get("bytesWritten").Int()
			}
		}
		s.finish(token.Slot, status, cause, bytes, packetsResult)
		return nil
	})
	cb.reject = js.FuncOf(func(this js.Value, args []js.Value) any {
		name := ""
		if len(args) > 0 {
			name = args[0].Get("name").String()
		}
		status, cause := internal.DOMExceptionStatus(name)
		s.finish(token.Slot, status, cause, 0, nil)
		return nil
	})
	var promise js.Value
	address := int(endpoint.Address.Number())
	if packets > 0 {
		lengths, code := internal.SplitIsoPacketLengths(len(buffer), packets, int(desc.MaxPacketSize&0x7ff), s.maxIsoPackets)
		if code != usb.OK {
			cb.active = false
			cb.resolve.Release()
			cb.reject.Release()
			return code
		}
		jsLengths := intsToJS(lengths)
		if endpoint.Address.Direction() == usb.In {
			promise = s.device.Call("isochronousTransferIn", address, jsLengths)
		} else {
			promise = s.device.Call("isochronousTransferOut", address, bytesToJS(buffer), jsLengths)
		}
	} else if endpoint.Address.Direction() == usb.In {
		promise = s.device.Call("transferIn", address, len(buffer))
	} else {
		promise = s.device.Call("transferOut", address, bytesToJS(buffer))
	}
	promise.Call("then", cb.resolve).Call("catch", cb.reject)
	return usb.OK
}

func (s *Session) finish(slot uint32, status usb.Code, cause int64, bytes int, packets []usb.PacketResult) {
	if int(slot) >= len(s.slots) {
		return
	}
	cb := &s.slots[slot]
	if !cb.active {
		return
	}
	if bytes < 0 {
		bytes = 0
	}
	if bytes > len(cb.buffer) {
		bytes = len(cb.buffer)
	}
	cb.status, cb.cause, cb.bytes = status, cause, bytes
	cb.packetResults = packets
	s.events.Push(internal.Event{PoolSlot: slot, NativeSlot: slot, Generation: cb.token.Generation, Status: status, Cause: cause, Bytes: uint64(bytes), IsoPackets: len(packets)})
}

func (s *Session) Cancel(usb.Token) usb.Code { return usb.Unsupported }

func readIsoPackets(result js.Value, count int, in bool) []usb.PacketResult {
	out := make([]usb.PacketResult, count)
	packets := result.Get("packets")
	if !packets.Truthy() {
		return out
	}
	for i := 0; i < count && i < packets.Length(); i++ {
		p := packets.Index(i)
		status, cause := internal.TransferStatus(p.Get("status").String())
		bytes := 0
		if in {
			if d := p.Get("data"); d.Truthy() {
				bytes = d.Get("byteLength").Int()
			}
		} else {
			bytes = p.Get("bytesWritten").Int()
		}
		out[i] = usb.PacketResult{Bytes: bytes, Status: status, Cause: cause}
	}
	return out
}
