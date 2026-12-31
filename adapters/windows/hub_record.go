package windows

import (
	"encoding/binary"

	"github.com/ardnew/softusb/usb"
)

// USB_NODE_INFORMATION and USB_NODE_CONNECTION_INFORMATION_EX are packed by
// usbioctl.h, not Go-aligned.
const (
	hubNodeInfoBytes         = 76
	hubConnectionHeaderBytes = 35
	hubConnectionV2Bytes     = 16
)

type hubConnectionRecord struct {
	ConnectionIndex                               uint32
	DeviceDescriptor                              usb.DeviceDescriptor
	CurrentConfigurationValue, Speed, DeviceIsHub byte
	DeviceAddress                                 uint16
	NumberOfOpenPipes, ConnectionStatus           uint32
}

// decodeHubInfo extracts bNumberOfPorts from a packed USB_NODE_INFORMATION.
func decodeHubInfo(raw []byte) (uint8, usb.Code) {
	if len(raw) < 7 {
		return 0, usb.ShortBuffer
	}
	if binary.LittleEndian.Uint32(raw[0:4]) != 0 || raw[4] < 7 {
		return 0, usb.Malformed
	}
	return raw[6], usb.OK
}

// decodeHubConnectionV2 decodes USB_NODE_CONNECTION_INFORMATION_EX_V2 flags to
// distinguish SuperSpeed (5 Gbps) from SuperSpeedPlus (10 Gbps+).
func decodeHubConnectionV2(raw []byte) (superSpeed, superSpeedPlus bool, code usb.Code) {
	if len(raw) < hubConnectionV2Bytes {
		return false, false, usb.ShortBuffer
	}
	flags := binary.LittleEndian.Uint32(raw[12:16])
	return flags&0x01 != 0, flags&0x04 != 0, usb.OK
}

func decodeHubConnection(raw []byte) (hubConnectionRecord, usb.Code) {
	if len(raw) < hubConnectionHeaderBytes {
		return hubConnectionRecord{}, usb.ShortBuffer
	}
	status := binary.LittleEndian.Uint32(raw[31:35])
	var descriptor usb.DeviceDescriptor
	if status == 1 {
		var code usb.Code
		descriptor, code = usb.DecodeDeviceDescriptor(raw[4:22])
		if code != usb.OK {
			return hubConnectionRecord{}, code
		}
	}
	return hubConnectionRecord{
		ConnectionIndex:           binary.LittleEndian.Uint32(raw[0:4]),
		DeviceDescriptor:          descriptor,
		CurrentConfigurationValue: raw[22],
		Speed:                     raw[23],
		DeviceIsHub:               raw[24],
		DeviceAddress:             binary.LittleEndian.Uint16(raw[25:27]),
		NumberOfOpenPipes:         binary.LittleEndian.Uint32(raw[27:31]),
		ConnectionStatus:          status,
	}, usb.OK
}
