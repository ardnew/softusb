package usb

import "unicode/utf8"

// WebUSB descriptor and vendor-request constants (WebUSB specification).
const (
	WebUSBVersion       uint16 = 0x0100
	WebUSBDescriptorURL uint8  = 3
	WebUSBRequestGetURL uint16 = 2

	WebUSBSchemeHTTP  uint8 = 0
	WebUSBSchemeHTTPS uint8 = 1
	WebUSBSchemeEmpty uint8 = 255
)

// WebUSBPlatformUUID is the wire-order (little-endian) UUID for the WebUSB
// Platform Capability descriptor: {3408b638-09a9-47a0-8bfd-a0768815b665}.
var WebUSBPlatformUUID = [16]byte{
	0x38, 0xb6, 0x08, 0x34,
	0xa9, 0x09,
	0xa0, 0x47,
	0x8b, 0xfd,
	0xa0, 0x76, 0x88, 0x15, 0xb6, 0x65,
}

// BOSDescriptor is the five-byte Binary Device Object Store header.
type BOSDescriptor struct {
	TotalLength   uint16
	NumDeviceCaps uint8
}

// DecodeBOSDescriptor decodes the five-byte BOS header from src.
func DecodeBOSDescriptor(src []byte) (BOSDescriptor, Code) {
	if c := checkDescriptor(src, 5, DescriptorBOS); c != OK {
		return BOSDescriptor{}, c
	}
	if src[0] != 5 {
		return BOSDescriptor{}, Malformed
	}
	total := get16(src[2:4])
	if total < 5 {
		return BOSDescriptor{}, Malformed
	}
	return BOSDescriptor{
		TotalLength:   total,
		NumDeviceCaps: src[4],
	}, OK
}

// ValidateBOS checks a complete BOS descriptor blob and its child device
// capability descriptors.
func ValidateBOS(src []byte) Code {
	bos, c := DecodeBOSDescriptor(src)
	if c != OK {
		return c
	}
	if len(src) != int(bos.TotalLength) {
		return Malformed
	}
	it := NewDescriptorIter(src[5:])
	count := 0
	for {
		d, ok, code := it.Next()
		if code != OK {
			return code
		}
		if !ok {
			break
		}
		if d.Type != DescriptorDeviceCapability || len(d.Raw) < 3 {
			return Malformed
		}
		count++
	}
	if count != int(bos.NumDeviceCaps) {
		return Malformed
	}
	return OK
}

// MarshalBOS writes a BOS header followed by caps into dst without allocating.
func MarshalBOS(dst []byte, caps ...[]byte) (int, Code) {
	if len(caps) > 255 {
		return 0, Malformed
	}
	total := 5
	for _, capDesc := range caps {
		if len(capDesc) < 3 || len(capDesc) > 255 ||
			int(capDesc[0]) != len(capDesc) ||
			capDesc[1] != DescriptorDeviceCapability {
			return 0, Malformed
		}
		total += len(capDesc)
	}
	if total > 0xffff {
		return 0, Malformed
	}
	if len(dst) < total {
		return 0, ShortBuffer
	}
	dst[0] = 5
	dst[1] = DescriptorBOS
	put16(dst[2:4], uint16(total))
	dst[4] = uint8(len(caps))
	off := 5
	for _, capDesc := range caps {
		copy(dst[off:], capDesc)
		off += len(capDesc)
	}
	return total, OK
}

// WebUSBPlatformCapability is the 24-byte WebUSB Platform Capability device
// capability descriptor embedded inside a BOS descriptor.
type WebUSBPlatformCapability struct {
	Version     uint16
	VendorCode  uint8
	LandingPage uint8
}

// MarshalTo encodes c into the first 24 bytes of dst. A zero Version defaults
// to [WebUSBVersion] (0x0100).
func (c WebUSBPlatformCapability) MarshalTo(dst []byte) Code {
	if len(dst) < 24 {
		return ShortBuffer
	}
	version := c.Version
	if version == 0 {
		version = WebUSBVersion
	}
	dst[0] = 24
	dst[1] = DescriptorDeviceCapability
	dst[2] = CapabilityPlatform
	dst[3] = 0
	copy(dst[4:20], WebUSBPlatformUUID[:])
	put16(dst[20:22], version)
	dst[22] = c.VendorCode
	dst[23] = c.LandingPage
	return OK
}

// DecodeWebUSBPlatformCapability decodes a 24-byte WebUSB Platform Capability
// descriptor from src.
func DecodeWebUSBPlatformCapability(
	src []byte,
) (WebUSBPlatformCapability, Code) {
	if c := checkDescriptor(src, 24, DescriptorDeviceCapability); c != OK {
		return WebUSBPlatformCapability{}, c
	}
	if src[0] != 24 || src[2] != CapabilityPlatform || src[3] != 0 {
		return WebUSBPlatformCapability{}, Malformed
	}
	var uuid [16]byte
	copy(uuid[:], src[4:20])
	if uuid != WebUSBPlatformUUID {
		return WebUSBPlatformCapability{}, Malformed
	}
	return WebUSBPlatformCapability{
		Version:     get16(src[20:22]),
		VendorCode:  src[22],
		LandingPage: src[23],
	}, OK
}

// EncodeWebUSBURL encodes a WebUSB URL descriptor into dst. The url string
// must be valid UTF-8 without the scheme prefix (unless scheme is
// [WebUSBSchemeEmpty]).
func EncodeWebUSBURL(dst []byte, scheme uint8, url string) (int, Code) {
	if scheme != WebUSBSchemeHTTP && scheme != WebUSBSchemeHTTPS &&
		scheme != WebUSBSchemeEmpty {
		return 0, Malformed
	}
	if !utf8.ValidString(url) {
		return 0, Malformed
	}
	n := 3 + len(url)
	if n > 255 {
		return 0, Malformed
	}
	if len(dst) < n {
		return 0, ShortBuffer
	}
	dst[0] = uint8(n)
	dst[1] = WebUSBDescriptorURL
	dst[2] = scheme
	copy(dst[3:n], url)
	return n, OK
}

// DecodeWebUSBURL decodes a WebUSB URL descriptor from src.
func DecodeWebUSBURL(src []byte) (uint8, string, Code) {
	if c := checkDescriptor(src, 3, WebUSBDescriptorURL); c != OK {
		return 0, "", c
	}
	n := int(src[0])
	scheme := src[2]
	if scheme != WebUSBSchemeHTTP && scheme != WebUSBSchemeHTTPS &&
		scheme != WebUSBSchemeEmpty {
		return 0, "", Malformed
	}
	raw := src[3:n]
	if !utf8.Valid(raw) {
		return 0, "", Malformed
	}
	return scheme, string(raw), OK
}
