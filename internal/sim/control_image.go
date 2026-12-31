package sim

import "github.com/ardnew/softusb/usb"

// KeyboardDescriptor describes an unnumbered eight-byte boot keyboard Input
// report and one-byte LED Output report. The probe does not inject key events.
var KeyboardDescriptor = []byte{
	0x05, 0x01, 0x09, 0x06, 0xa1, 0x01,
	0x05, 0x07, 0x19, 0xe0, 0x29, 0xe7, 0x15, 0x00, 0x25, 0x01,
	0x75, 0x01, 0x95, 0x08, 0x81, 0x02,
	0x95, 0x01, 0x75, 0x08, 0x81, 0x01,
	0x95, 0x05, 0x75, 0x01, 0x05, 0x08, 0x19, 0x01, 0x29, 0x05, 0x91, 0x02,
	0x95, 0x01, 0x75, 0x03, 0x91, 0x01,
	0x95, 0x06, 0x75, 0x08, 0x15, 0x00, 0x25, 0x65,
	0x05, 0x07, 0x19, 0x00, 0x29, 0x65, 0x81, 0x00, 0xc0,
}

// ControlImages uses caller-owned storage, including slice headers. These are
// virtual control-probe identities, not a licensed VID/PID for physical
// release.
// HID interface0, CDC control1/data2, BOT3; CDC alternate1 disables data pipes.
// BOT here is control coverage only, not an implemented storage function.
type ControlImages struct {
	Full, High                                       usb.Image
	fullDevice, highDevice                           [18]byte
	fullQualifier, highQualifier                     [10]byte
	fullConfig, highConfig, fullOther, highOther     [132]byte
	fullList, highList, fullOtherList, highOtherList [1][]byte
	languages                                        [4]byte
	strings                                          [3][64]byte
	localized                                        [3]usb.LocalizedString
}

func (i *ControlImages) Init() usb.Code {
	if c := i.device(i.fullDevice[:], usb.Full); c != usb.OK {
		return c
	}
	if c := i.device(i.highDevice[:], usb.High); c != usb.OK {
		return c
	}
	qualifier := usb.DeviceQualifierDescriptor{
		USB:               0x0200,
		Class:             0xef,
		Subclass:          2,
		Protocol:          1,
		MaxPacketSize0:    64,
		NumConfigurations: 1,
	}
	if c := qualifier.MarshalTo(i.fullQualifier[:]); c != usb.OK {
		return c
	}
	if c := qualifier.MarshalTo(i.highQualifier[:]); c != usb.OK {
		return c
	}
	if c := i.configuration(i.fullConfig[:], usb.Full); c != usb.OK {
		return c
	}
	if c := i.configuration(i.highConfig[:], usb.High); c != usb.OK {
		return c
	}
	copy(i.fullOther[:], i.highConfig[:])
	i.fullOther[1] = usb.DescriptorOtherSpeedConfiguration
	copy(i.highOther[:], i.fullConfig[:])
	i.highOther[1] = usb.DescriptorOtherSpeedConfiguration
	if _, c := usb.EncodeLANGIDs(
		[]uint16{0x0409},
		i.languages[:],
	); c != usb.OK {
		return c
	}
	labels := [3][]rune{
		{
			's',
			'o',
			'f',
			't',
			'u',
			's',
			'b',
			' ',
			's',
			'i',
			'm',
			'u',
			'l',
			'a',
			't',
			'o',
			'r',
		},
		{
			'C',
			'o',
			'n',
			't',
			'r',
			'o',
			'l',
			' ',
			'p',
			'h',
			'a',
			's',
			'e',
			' ',
			'p',
			'r',
			'o',
			'b',
			'e',
		},
		{'v', 'i', 'r', 't', 'u', 'a', 'l', '-', 'o', 'n', 'l', 'y'},
	}
	for n, label := range labels {
		size, c := usb.EncodeStringUTF16(label, i.strings[n][:])
		if c != usb.OK {
			return c
		}
		i.localized[n] = usb.LocalizedString{
			Index:    uint8(n + 1),
			Language: 0x0409,
			Data:     i.strings[n][:size],
		}
	}
	i.fullList[0] = i.fullConfig[:]
	i.highList[0] = i.highConfig[:]
	i.fullOtherList[0] = i.fullOther[:]
	i.highOtherList[0] = i.highOther[:]
	i.Full = usb.Image{
		Speed:          usb.Full,
		Device:         i.fullDevice[:],
		Configurations: i.fullList[:],
		Qualifier:      i.fullQualifier[:],
		OtherSpeed:     i.fullOtherList[:],
		Languages:      i.languages[:],
		Strings:        i.localized[:],
	}
	i.High = usb.Image{
		Speed:          usb.High,
		Device:         i.highDevice[:],
		Configurations: i.highList[:],
		Qualifier:      i.highQualifier[:],
		OtherSpeed:     i.highOtherList[:],
		Languages:      i.languages[:],
		Strings:        i.localized[:],
	}
	if c := i.Full.Validate(); c != usb.OK {
		return c
	}
	return i.High.Validate()
}

func (i *ControlImages) device(dst []byte, speed usb.Speed) usb.Code {
	return (usb.DeviceDescriptor{USB: 0x0200, Class: 0xef, Subclass: 2, Protocol: 1, MaxPacketSize0: 64, VendorID: 0xffff, ProductID: 0xffff, Device: 0x0200, Manufacturer: 1, Product: 2, SerialNumber: 3, NumConfigurations: 1}).MarshalTo(
		dst,
	)
}

func (i *ControlImages) configuration(dst []byte, speed usb.Speed) usb.Code {
	if len(dst) != 132 {
		return usb.ShortBuffer
	}
	copy(dst, []byte{
		9, 2, 132, 0, 4, 1, 0, 0xa0, 50,
		9, 4, 0, 0, 1, 3, 1, 1, 0,
		9, 0x21, 0x11, 0x01, 0, 1, 0x22, byte(len(KeyboardDescriptor)), 0,
		7, 5, 0x81, 3, 8, 0, 8,
		8, 11, 1, 2, 2, 2, 1, 0,
		9, 4, 1, 0, 1, 2, 2, 1, 0,
		5, 0x24, 0, 0x20, 0x01,
		5, 0x24, 1, 0, 2,
		4, 0x24, 2, 6,
		5, 0x24, 6, 1, 2,
		7, 5, 0x82, 3, 16, 0, 16,
		9, 4, 2, 0, 2, 0x0a, 0, 0, 0,
		7, 5, 0x03, 2, 64, 0, 0,
		7, 5, 0x83, 2, 64, 0, 0,
		9, 4, 2, 1, 0, 0x0a, 0, 0, 0,
		9, 4, 3, 0, 2, 8, 6, 0x50, 0,
		7, 5, 0x04, 2, 64, 0, 0,
		7, 5, 0x84, 2, 64, 0, 0,
	})
	if speed == usb.High {
		dst[33] = 7
		dst[76] = 8
		// Endpoint max packet size fields at byte positions derived from the
		// generated descriptor walk, rather than patching every byte valued64.
		iter := usb.NewDescriptorIter(dst)
		for {
			descriptor, ok, c := iter.Next()
			if c != usb.OK {
				return c
			}
			if !ok {
				break
			}
			if descriptor.Type == usb.DescriptorEndpoint &&
				descriptor.Raw[3] == byte(usb.Bulk) {
				dst[descriptor.Offset+4] = 0
				dst[descriptor.Offset+5] = 2
			}
		}
	}
	return usb.ValidateGeneratedConfig(dst, speed)
}
