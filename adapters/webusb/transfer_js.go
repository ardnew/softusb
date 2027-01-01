//go:build js && wasm

package webusb

import (
	"github.com/ardnew/softusb/adapters/webusb/internal"
	"github.com/ardnew/softusb/host"
	"github.com/ardnew/softusb/usb"
	"syscall/js"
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
		status, cause := internal.TransferStatus(result.Get("status").String())
		var packetsResult []usb.PacketResult
		if packets > 0 {
			packetsResult = readIsoPackets(result, packets)
		}
		bytes := 0
		if endpoint.Address.Direction() == usb.In {
			bytes = dataViewToBytes(buffer, result.Get("data"))
			if result.Get("data").Get("byteLength").Int() > len(buffer) {
				status, cause = usb.Malformed, internal.CauseBabble
			}
		} else {
			bytes = result.Get("bytesWritten").Int()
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
		if endpoint.Address.Direction() == usb.In {
			promise = s.device.Call("isochronousTransferIn", address, lengths)
		} else {
			promise = s.device.Call("isochronousTransferOut", address, bytesToJS(buffer), lengths)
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

func readIsoPackets(result js.Value, count int) []usb.PacketResult {
	out := make([]usb.PacketResult, count)
	packets := result.Get("packets")
	for i := 0; i < count && i < packets.Length(); i++ {
		p := packets.Index(i)
		status, cause := internal.TransferStatus(p.Get("status").String())
		bytes := p.Get("bytesWritten").Int()
		if n := p.Get("bytesReceived").Int(); n > 0 {
			bytes = n
		}
		out[i] = usb.PacketResult{Bytes: bytes, Status: status, Cause: cause}
	}
	return out
}
