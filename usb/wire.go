package usb

// Setup is the eight-byte USB SETUP packet. Value, Index, and Length are
// encoded little-endian; RequestType and Request retain their wire bytes.
type Setup struct {
	RequestType uint8
	Request     uint8
	Value       uint16
	Index       uint16
	Length      uint16
}

// MarshalTo encodes s into dst. It leaves dst unchanged when it is too short.
func (s Setup) MarshalTo(dst []byte) Code {
	if len(dst) < 8 {
		return ShortBuffer
	}
	dst[0], dst[1] = s.RequestType, s.Request
	put16(dst[2:4], s.Value)
	put16(dst[4:6], s.Index)
	put16(dst[6:8], s.Length)
	return OK
}

// DecodeSetup decodes exactly the first eight bytes of src. Additional bytes
// are ignored so callers can decode a packet from a larger receive buffer.
func DecodeSetup(src []byte) (Setup, Code) {
	if len(src) < 8 {
		return Setup{}, ShortBuffer
	}
	return Setup{
		RequestType: src[0],
		Request:     src[1],
		Value:       get16(src[2:4]),
		Index:       get16(src[4:6]),
		Length:      get16(src[6:8]),
	}, OK
}

func get16(b []byte) uint16    { return uint16(b[0]) | uint16(b[1])<<8 }
func put16(b []byte, v uint16) { b[0] = byte(v); b[1] = byte(v >> 8) }
