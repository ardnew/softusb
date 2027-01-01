package usb

import (
	"unicode/utf16"
	"unicode/utf8"
)

// Microsoft OS 2.0 descriptor constants.
const (
	// MSOS20Windows81 is the minimum Windows version (Windows 8.1) for MS OS
	// 2.0.
	MSOS20Windows81 uint32 = 0x06030000

	// Vendor request wIndex values for MS OS 2.0.
	MSOS20RequestGetDescriptorSet  uint16 = 0x07
	MSOS20RequestSetAltEnumeration uint16 = 0x08

	// MS OS 2.0 descriptor types (wDescriptorType).
	MSOS20SetHeaderDescriptor       uint16 = 0x00
	MSOS20SubsetHeaderConfiguration uint16 = 0x01
	MSOS20SubsetHeaderFunction      uint16 = 0x02
	MSOS20FeatureCompatibleID       uint16 = 0x03
	MSOS20FeatureRegistryProperty   uint16 = 0x04

	// Registry property data types (wPropertyDataType).
	MSOS20RegSZ                uint16 = 1
	MSOS20RegExpandSZ          uint16 = 2
	MSOS20RegBinary            uint16 = 3
	MSOS20RegDWORDLittleEndian uint16 = 4
	MSOS20RegDWORDBigEndian    uint16 = 5
	MSOS20RegLink              uint16 = 6
	MSOS20RegMultiSZ           uint16 = 7
)

// MSOS20PlatformUUID is the wire-order (little-endian) UUID for the Microsoft
// OS 2.0 Platform Capability descriptor:
// {D8DD60DF-4589-4CC7-9CD2-659D9E648A9F}.
var MSOS20PlatformUUID = [16]byte{
	0xdf, 0x60, 0xdd, 0xd8,
	0x89, 0x45,
	0xc7, 0x4c,
	0x9c, 0xd2,
	0x65, 0x9d, 0x9e, 0x64, 0x8a, 0x9f,
}

func get32(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

func put32(b []byte, v uint32) {
	b[0] = byte(v)
	b[1] = byte(v >> 8)
	b[2] = byte(v >> 16)
	b[3] = byte(v >> 24)
}

// MSOS20PlatformCapability is the 28-byte Microsoft OS 2.0 Platform Capability
// device capability descriptor (single descriptor set) embedded inside a BOS
// descriptor.
type MSOS20PlatformCapability struct {
	WindowsVersion      uint32
	DescriptorSetLength uint16
	VendorCode          uint8
	AltEnumCode         uint8
}

// MarshalTo encodes c into the first 28 bytes of dst. A zero WindowsVersion
// defaults to [MSOS20Windows81].
func (c MSOS20PlatformCapability) MarshalTo(dst []byte) Code {
	if len(dst) < 28 {
		return ShortBuffer
	}
	if c.DescriptorSetLength < 10 {
		return Malformed
	}
	ver := c.WindowsVersion
	if ver == 0 {
		ver = MSOS20Windows81
	}
	dst[0] = 28
	dst[1] = DescriptorDeviceCapability
	dst[2] = CapabilityPlatform
	dst[3] = 0
	copy(dst[4:20], MSOS20PlatformUUID[:])
	put32(dst[20:24], ver)
	put16(dst[24:26], c.DescriptorSetLength)
	dst[26] = c.VendorCode
	dst[27] = c.AltEnumCode
	return OK
}

// DecodeMSOS20PlatformCapability decodes a 28-byte MS OS 2.0 Platform
// Capability descriptor from src.
func DecodeMSOS20PlatformCapability(
	src []byte,
) (MSOS20PlatformCapability, Code) {
	if c := checkDescriptor(src, 28, DescriptorDeviceCapability); c != OK {
		return MSOS20PlatformCapability{}, c
	}
	if src[0] != 28 || src[2] != CapabilityPlatform || src[3] != 0 {
		return MSOS20PlatformCapability{}, Malformed
	}
	var uuid [16]byte
	copy(uuid[:], src[4:20])
	if uuid != MSOS20PlatformUUID {
		return MSOS20PlatformCapability{}, Malformed
	}
	total := get16(src[24:26])
	if total < 10 {
		return MSOS20PlatformCapability{}, Malformed
	}
	return MSOS20PlatformCapability{
		WindowsVersion:      get32(src[20:24]),
		DescriptorSetLength: total,
		VendorCode:          src[26],
		AltEnumCode:         src[27],
	}, OK
}

// MSOS20CompatibleID is the 20-byte Microsoft OS 2.0 Compatible ID feature
// descriptor. IDs are NUL-padded ASCII strings (e.g., "WINUSB").
type MSOS20CompatibleID struct {
	CompatibleID    [8]byte
	SubCompatibleID [8]byte
}

// MSOS20WinUSBCompatibleID returns a Compatible ID descriptor binding WinUSB.
func MSOS20WinUSBCompatibleID() MSOS20CompatibleID {
	var id MSOS20CompatibleID
	copy(id.CompatibleID[:], "WINUSB")
	return id
}

// MarshalTo encodes c into the first 20 bytes of dst.
func (c MSOS20CompatibleID) MarshalTo(dst []byte) Code {
	if len(dst) < 20 {
		return ShortBuffer
	}
	put16(dst[0:2], 20)
	put16(dst[2:4], MSOS20FeatureCompatibleID)
	copy(dst[4:12], c.CompatibleID[:])
	copy(dst[12:20], c.SubCompatibleID[:])
	return OK
}

// MarshalMSOS20RegistryProperty encodes a string-typed MS OS 2.0 Registry
// Property feature descriptor ([MSOS20RegSZ], [MSOS20RegExpandSZ],
// [MSOS20RegLink], or [MSOS20RegMultiSZ]) into dst.
//
// For [MSOS20RegMultiSZ] (such as "DeviceInterfaceGUIDs"), each value is
// NUL-terminated UTF-16LE followed by a final NUL terminator.
func MarshalMSOS20RegistryProperty(
	dst []byte,
	dataType uint16,
	name string,
	values ...string,
) (int, Code) {
	switch dataType {
	case MSOS20RegSZ, MSOS20RegExpandSZ, MSOS20RegLink:
		if len(values) != 1 {
			return 0, Malformed
		}
	case MSOS20RegMultiSZ:
		if len(values) == 0 {
			return 0, Malformed
		}
	default:
		return 0, Malformed
	}
	if name == "" || !utf8.ValidString(name) {
		return 0, Malformed
	}
	nameBytes := utf16LenBytes(name) + 2 // NUL-terminated UTF-16LE
	dataBytes := 0
	for _, v := range values {
		if !utf8.ValidString(v) {
			return 0, Malformed
		}
		dataBytes += utf16LenBytes(v) + 2
	}
	if dataType == MSOS20RegMultiSZ {
		dataBytes += 2 // extra terminating NUL
	}
	total := 10 + nameBytes + dataBytes
	if nameBytes > 0xffff || dataBytes > 0xffff || total > 0xffff {
		return 0, Malformed
	}
	if len(dst) < total {
		return 0, ShortBuffer
	}
	put16(dst[0:2], uint16(total))
	put16(dst[2:4], MSOS20FeatureRegistryProperty)
	put16(dst[4:6], dataType)
	put16(dst[6:8], uint16(nameBytes))
	off := 8 + encodeUTF16LENUL(dst[8:], name)
	put16(dst[off:off+2], uint16(dataBytes))
	off += 2
	for _, v := range values {
		off += encodeUTF16LENUL(dst[off:], v)
	}
	if dataType == MSOS20RegMultiSZ {
		dst[off], dst[off+1] = 0, 0
		off += 2
	}
	return off, OK
}

func utf16LenBytes(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xffff {
			n += 4
		} else {
			n += 2
		}
	}
	return n
}

func encodeUTF16LENUL(dst []byte, s string) int {
	off := 0
	for _, r := range s {
		if r > 0xffff {
			r1, r2 := utf16.EncodeRune(r)
			put16(dst[off:off+2], uint16(r1))
			put16(dst[off+2:off+4], uint16(r2))
			off += 4
		} else {
			put16(dst[off:off+2], uint16(r))
			off += 2
		}
	}
	dst[off], dst[off+1] = 0, 0
	return off + 2
}

// MarshalMSOS20FunctionSubset writes an MS OS 2.0 Function Subset header
// followed by its feature descriptors into dst.
func MarshalMSOS20FunctionSubset(
	dst []byte,
	firstInterface uint8,
	features ...[]byte,
) (int, Code) {
	return marshalMSOS20Subset(
		dst,
		MSOS20SubsetHeaderFunction,
		firstInterface,
		features...)
}

// MarshalMSOS20ConfigSubset writes an MS OS 2.0 Configuration Subset header
// followed by its child descriptors into dst.
func MarshalMSOS20ConfigSubset(
	dst []byte,
	configIndex uint8,
	children ...[]byte,
) (int, Code) {
	return marshalMSOS20Subset(
		dst,
		MSOS20SubsetHeaderConfiguration,
		configIndex,
		children...)
}

func marshalMSOS20Subset(
	dst []byte,
	descType uint16,
	index uint8,
	children ...[]byte,
) (int, Code) {
	total := 8
	for _, child := range children {
		if len(child) < 4 {
			return 0, Malformed
		}
		total += len(child)
	}
	if total > 0xffff {
		return 0, Malformed
	}
	if len(dst) < total {
		return 0, ShortBuffer
	}
	put16(dst[0:2], 8)
	put16(dst[2:4], descType)
	dst[4] = index
	dst[5] = 0
	put16(dst[6:8], uint16(total))
	off := 8
	for _, child := range children {
		copy(dst[off:], child)
		off += len(child)
	}
	return total, OK
}

// MarshalMSOS20DescriptorSet writes a complete MS OS 2.0 Descriptor Set
// (10-byte set header followed by children) into dst. A zero windowsVersion
// defaults to [MSOS20Windows81].
func MarshalMSOS20DescriptorSet(
	dst []byte,
	windowsVersion uint32,
	children ...[]byte,
) (int, Code) {
	total := 10
	for _, child := range children {
		if len(child) < 4 {
			return 0, Malformed
		}
		total += len(child)
	}
	if total > 0xffff {
		return 0, Malformed
	}
	if len(dst) < total {
		return 0, ShortBuffer
	}
	if windowsVersion == 0 {
		windowsVersion = MSOS20Windows81
	}
	put16(dst[0:2], 10)
	put16(dst[2:4], MSOS20SetHeaderDescriptor)
	put32(dst[4:8], windowsVersion)
	put16(dst[8:10], uint16(total))
	off := 10
	for _, child := range children {
		copy(dst[off:], child)
		off += len(child)
	}
	return total, OK
}

// ValidateMSOS20DescriptorSet checks the structure and lengths of a complete
// MS OS 2.0 Descriptor Set blob.
func ValidateMSOS20DescriptorSet(src []byte) Code {
	if len(src) < 10 {
		return ShortBuffer
	}
	if get16(src[0:2]) != 10 || get16(src[2:4]) != MSOS20SetHeaderDescriptor {
		return Malformed
	}
	if int(get16(src[8:10])) != len(src) {
		return Malformed
	}
	return validateMSOS20Children(src[10:])
}

func validateMSOS20Children(b []byte) Code {
	off := 0
	for off < len(b) {
		if len(b)-off < 4 {
			return Malformed
		}
		hdrLen := int(get16(b[off : off+2]))
		descType := get16(b[off+2 : off+4])
		if hdrLen < 4 || off+hdrLen > len(b) {
			return Malformed
		}
		switch descType {
		case MSOS20SubsetHeaderConfiguration, MSOS20SubsetHeaderFunction:
			if hdrLen != 8 || b[off+5] != 0 {
				return Malformed
			}
			subTotal := int(get16(b[off+6 : off+8]))
			if subTotal < 8 || off+subTotal > len(b) {
				return Malformed
			}
			if c := validateMSOS20Children(b[off+8 : off+subTotal]); c != OK {
				return c
			}
			off += subTotal
		case MSOS20FeatureCompatibleID:
			if hdrLen != 20 {
				return Malformed
			}
			off += 20
		case MSOS20FeatureRegistryProperty:
			if hdrLen < 10 {
				return Malformed
			}
			nameLen := int(get16(b[off+6 : off+8]))
			if 8+nameLen+2 > hdrLen {
				return Malformed
			}
			dataLen := int(get16(b[off+8+nameLen : off+10+nameLen]))
			if 10+nameLen+dataLen != hdrLen {
				return Malformed
			}
			off += hdrLen
		default:
			off += hdrLen
		}
	}
	return OK
}
