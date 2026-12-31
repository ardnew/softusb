package windows

import "github.com/ardnew/softusb/usb"

type usbdIsoPacketDescriptor struct {
	Offset uint32
	Length uint32
	Status uint32
}

// collectIsoPackets reads native packet outcomes only after native completion.
// Offsets are relative to this request's registered buffer, never compacted.
func collectIsoPackets(
	destination, source []byte,
	native []usbdIsoPacketDescriptor,
	requested []uint32,
	packets []usb.PacketResult,
	result usb.Result,
) (usb.Result, usb.Code) {
	if len(native) != len(requested) || len(packets) < len(requested) ||
		len(source) < len(destination) {
		return usb.Result{}, usb.AdapterFault
	}
	packets = packets[:len(requested)]
	offset := 0
	for i, packet := range native {
		length := requested[i]
		if offset > len(destination) ||
			uint64(length) > uint64(len(destination)-offset) {
			return usb.Result{}, usb.AdapterFault
		}
		part := usb.PacketResult{
			Status: usbdCode(packet.Status),
			Cause:  int64(packet.Status),
		}
		n := int(packet.Length)
		if packet.Offset != uint32(offset) || packet.Length > length {
			n, part.Status, part.Cause = 0, usb.AdapterFault, 13 // ERROR_INVALID_DATA
		} else if n != 0 {
			copy(destination[offset:offset+n], source[offset:offset+n])
		}
		part.Bytes = n
		packets[i] = part
		result.Bytes += n
		if part.Status == usb.AdapterFault ||
			(part.Status != usb.OK && result.Status == usb.OK) {
			result.Status, result.Cause = part.Status, part.Cause
		}
		offset += int(length)
	}
	if offset != len(destination) {
		return usb.Result{}, usb.AdapterFault
	}
	result.Packets = packets
	return result, usb.OK
}
