package internal

import "github.com/ardnew/softusb/usb"

func DeviceDescriptorSetup() usb.Setup {
	return usb.Setup{RequestType: 0x80, Request: 6, Value: uint16(usb.DescriptorDevice) << 8, Length: 18}
}

func ConfigHeaderSetup(index uint8) usb.Setup {
	return usb.Setup{
		RequestType: 0x80,
		Request:     6,
		Value:       uint16(usb.DescriptorConfiguration)<<8 | uint16(index),
		Length:      9,
	}
}

func ConfigFullSetup(index uint8, totalLength uint16) usb.Setup {
	setup := ConfigHeaderSetup(index)
	setup.Length = totalLength
	return setup
}

func ParseConfigTotalLength(header []byte) (uint16, usb.Code) {
	descriptor, code := usb.DecodeConfigDescriptor(header)
	return descriptor.TotalLength, code
}

func SplitIsoPacketLengths(totalBytes, packetCount, maxPacketSize, maxIsoPackets int) ([]int, usb.Code) {
	if totalBytes < 0 || packetCount < 1 || maxPacketSize < 1 || maxIsoPackets < 0 {
		return nil, usb.Malformed
	}
	if packetCount > maxIsoPackets {
		return nil, usb.Exhausted
	}
	if totalBytes/packetCount > maxPacketSize ||
		totalBytes/packetCount == maxPacketSize && totalBytes%packetCount != 0 {
		return nil, usb.Malformed
	}

	lengths := make([]int, packetCount)
	base, remainder := totalBytes/packetCount, totalBytes%packetCount
	for i := range lengths {
		lengths[i] = base
		if i < remainder {
			lengths[i]++
		}
	}
	return lengths, usb.OK
}
