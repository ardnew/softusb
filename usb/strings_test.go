package usb

import "testing"

func TestLanguageIDDescriptorRoundTripAndBounds(t *testing.T) {
	ids := []uint16{0x0409, 0x0411, 0x0804}
	b := make([]byte, 8)
	n, c := EncodeLANGIDs(ids, b)
	if c != OK || n != 8 {
		t.Fatalf("encode = %d %v", n, c)
	}
	got := make([]uint16, 3)
	if n, c = DecodeLANGIDs(b, got); c != OK || n != 3 {
		t.Fatalf("decode = %d %v", n, c)
	}
	for i := range ids {
		if got[i] != ids[i] {
			t.Fatalf("id %d = %#x", i, got[i])
		}
	}
	short := make([]byte, 7)
	if n, c = EncodeLANGIDs(ids, short); c != ShortBuffer || n != 8 {
		t.Fatalf("short encode = %d %v", n, c)
	}
	dst := []uint16{0xaaaa}
	if n, c = DecodeLANGIDs(
		b,
		dst,
	); c != ShortBuffer || n != 3 ||
		dst[0] != 0xaaaa {
		t.Fatalf("short decode modified or misreported: %d %v %x", n, c, dst)
	}
	for _, bad := range [][]byte{{0, 3}, {3, 3, 0}, {4, 3, 0}, {4, 2, 0, 0}} {
		if _, c := DecodeLANGIDs(bad, make([]uint16, 4)); c == OK {
			t.Errorf("accepted malformed LANGID descriptor %x", bad)
		}
	}
}

func TestUTF16SupplementaryCharactersAndInvalidSurrogates(t *testing.T) {
	text := []rune{'A', 0x1f642, 'é'}
	b := make([]byte, 10)
	n, c := EncodeStringUTF16(text, b)
	if c != OK || n != 10 {
		t.Fatalf("encode=%d %v", n, c)
	}
	if b[0] != 10 || b[1] != DescriptorString || b[4] != 0x3d || b[5] != 0xd8 ||
		b[6] != 0x42 ||
		b[7] != 0xde {
		t.Fatalf("UTF-16LE pair bytes incorrect: %x", b)
	}
	decoded := make([]rune, 3)
	n, c = DecodeStringUTF16(b, decoded)
	if c != OK || n != 3 {
		t.Fatalf("decode=%d %v", n, c)
	}
	for i := range text {
		if decoded[i] != text[i] {
			t.Fatalf("rune %d = %U want %U", i, decoded[i], text[i])
		}
	}
	for _, bad := range [][]byte{{4, 3, 0, 0xd8}, {4, 3, 0, 0xdc}, {6, 3, 0, 0xd8, 0x41, 0}, {5, 3, 0, 0xd8, 0}} {
		if _, c := DecodeStringUTF16(bad, make([]rune, 4)); c != Malformed {
			t.Errorf("accepted invalid UTF-16 %x: %v", bad, c)
		}
	}
}

func TestUTF16CodecDoesNotPartiallyWrite(t *testing.T) {
	b := []byte{0xaa, 0xaa}
	if n, c := EncodeStringUTF16(
		[]rune{0x1f642},
		b,
	); c != ShortBuffer || n != 6 ||
		b[0] != 0xaa {
		t.Fatalf("short encode = %d %v %x", n, c, b)
	}
	in := []byte{6, 3, 0x41, 0, 0x42, 0}
	dst := []rune{'x'}
	if n, c := DecodeStringUTF16(
		in,
		dst,
	); c != ShortBuffer || n != 2 ||
		dst[0] != 'x' {
		t.Fatalf("short decode = %d %v %q", n, c, dst)
	}
	if _, c := EncodeStringUTF16(
		[]rune{0xd800},
		make([]byte, 8),
	); c != Malformed {
		t.Fatalf("surrogate rune accepted: %v", c)
	}
	if _, c := EncodeStringUTF16(
		[]rune{0x110000},
		make([]byte, 8),
	); c != Malformed {
		t.Fatalf("out-of-range rune accepted: %v", c)
	}
}
