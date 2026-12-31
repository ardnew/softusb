package usb

// DecodeLANGIDs reads a USB string descriptor zero into caller storage. The
// descriptor must contain an even number of bytes, include its two-byte header,
// and report a length equal to the supplied descriptor length.
func DecodeLANGIDs(src []byte, dst []uint16) (int, Code) {
	if len(src) < 2 {
		return 0, ShortBuffer
	}
	if src[1] != DescriptorString || src[0] < 2 || src[0]&1 != 0 ||
		int(src[0]) != len(src) {
		return 0, Malformed
	}
	n := (len(src) - 2) / 2
	if len(dst) < n {
		return n, ShortBuffer
	}
	for i := 0; i < n; i++ {
		dst[i] = get16(src[2+i*2 : 4+i*2])
	}
	return n, OK
}

// EncodeLANGIDs writes a LANGID string descriptor into caller storage.
func EncodeLANGIDs(ids []uint16, dst []byte) (int, Code) {
	n := 2 + 2*len(ids)
	if n > 255 {
		return 0, Malformed
	}
	if len(dst) < n {
		return n, ShortBuffer
	}
	dst[0], dst[1] = byte(n), DescriptorString
	for i, v := range ids {
		put16(dst[2+2*i:4+2*i], v)
	}
	return n, OK
}

// stringScalarCount validates a complete UTF-16 descriptor without decoding
// into scratch storage. Keeping this separate avoids target heap allocation.
func stringScalarCount(src []byte) (int, Code) {
	if len(src) < 2 {
		return 0, ShortBuffer
	}
	if src[1] != DescriptorString || src[0] < 2 || src[0]&1 != 0 ||
		int(src[0]) != len(src) {
		return 0, Malformed
	}
	units := (len(src) - 2) / 2
	count := 0
	for i := 0; i < units; i++ {
		u := get16(src[2+2*i : 4+2*i])
		if u >= 0xd800 && u <= 0xdbff {
			if i+1 >= units {
				return 0, Malformed
			}
			lo := get16(src[4+2*i : 6+2*i])
			if lo < 0xdc00 || lo > 0xdfff {
				return 0, Malformed
			}
			i++
		} else if u >= 0xdc00 && u <= 0xdfff {
			return 0, Malformed
		}
		count++
	}
	return count, OK
}

// DecodeStringUTF16 decodes a complete USB string descriptor into dst. It
// validates surrogate pairing and performs no partial write if dst is too
// small.
func DecodeStringUTF16(src []byte, dst []rune) (int, Code) {
	count, c := stringScalarCount(src)
	if c != OK {
		return 0, c
	}
	units := (len(src) - 2) / 2
	if len(dst) < count {
		return count, ShortBuffer
	}
	j := 0
	for i := 0; i < units; i++ {
		u := get16(src[2+2*i : 4+2*i])
		if u >= 0xd800 && u <= 0xdbff {
			lo := get16(src[4+2*i : 6+2*i])
			i++
			dst[j] = rune(
				0x10000 + (uint32(u-0xd800) << 10) + uint32(lo-0xdc00),
			)
		} else {
			dst[j] = rune(u)
		}
		j++
	}
	return count, OK
}

// EncodeStringUTF16 encodes Unicode scalar values as a complete UTF-16LE USB
// string descriptor. Invalid scalar values are rejected without writing.
func EncodeStringUTF16(src []rune, dst []byte) (int, Code) {
	n := 2
	for _, r := range src {
		if r < 0 || r > 0x10ffff || r >= 0xd800 && r <= 0xdfff {
			return 0, Malformed
		}
		if r <= 0xffff {
			n += 2
		} else {
			n += 4
		}
		if n > 255 {
			return 0, Malformed
		}
	}
	if len(dst) < n {
		return n, ShortBuffer
	}
	dst[0], dst[1] = byte(n), DescriptorString
	off := 2
	for _, r := range src {
		if r <= 0xffff {
			put16(dst[off:off+2], uint16(r))
			off += 2
		} else {
			x := uint32(r) - 0x10000
			put16(dst[off:off+2], uint16(0xd800+(x>>10)))
			put16(dst[off+2:off+4], uint16(0xdc00+(x&0x3ff)))
			off += 4
		}
	}
	return n, OK
}
