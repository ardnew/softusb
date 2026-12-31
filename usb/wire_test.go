package usb

import "testing"

func TestSetupLittleEndianAndShortStorage(t *testing.T) {
	s := Setup{
		RequestType: 0x81,
		Request:     6,
		Value:       0x1234,
		Index:       0xabcd,
		Length:      0x5678,
	}
	dst := []byte{9, 9, 9, 9, 9, 9, 9, 9, 0xee}
	if c := s.MarshalTo(dst); c != OK {
		t.Fatal(c)
	}
	want := []byte{0x81, 6, 0x34, 0x12, 0xcd, 0xab, 0x78, 0x56, 0xee}
	for i := range want {
		if dst[i] != want[i] {
			t.Fatalf("byte %d: %x != %x", i, dst[i], want[i])
		}
	}
	got, c := DecodeSetup(dst)
	if c != OK || got != s {
		t.Fatalf("decode = %#v, %v", got, c)
	}
	short := []byte{1, 2, 3, 4, 5, 6, 7}
	before := append([]byte(nil), short...)
	if c := s.MarshalTo(short); c != ShortBuffer {
		t.Fatalf("short encode code %v", c)
	}
	for i := range short {
		if short[i] != before[i] {
			t.Fatal("short encode modified destination")
		}
	}
	if _, c := DecodeSetup(short); c != ShortBuffer {
		t.Fatalf("short decode code %v", c)
	}
}

func TestFixedDescriptorCodecBoundaries(t *testing.T) {
	devices := []struct {
		size int
		enc  func([]byte) Code
		dec  func([]byte) Code
	}{
		{18, func(b []byte) Code {
			return (DeviceDescriptor{USB: 0x210, VendorID: 0x1234, ProductID: 0xabcd, NumConfigurations: 2}).MarshalTo(
				b,
			)
		}, func(b []byte) Code {
			d, c := DecodeDeviceDescriptor(b)
			if c == OK &&
				(d.USB != 0x210 || d.VendorID != 0x1234 || d.ProductID != 0xabcd || d.NumConfigurations != 2) {
				t.Fatalf("device fields lost: %#v", d)
			}
			return c
		}},
		{10, func(b []byte) Code {
			return (DeviceQualifierDescriptor{USB: 0x200, MaxPacketSize0: 64, NumConfigurations: 1}).MarshalTo(
				b,
			)
		}, func(b []byte) Code {
			d, c := DecodeDeviceQualifierDescriptor(b)
			if c == OK && (d.USB != 0x200 || d.MaxPacketSize0 != 64) {
				t.Fatalf("qualifier fields lost: %#v", d)
			}
			return c
		}},
		{9, func(b []byte) Code {
			return (ConfigDescriptor{TotalLength: 9, NumInterfaces: 1, Value: 7, Attributes: 0x80}).MarshalTo(
				b,
			)
		}, func(b []byte) Code {
			d, c := DecodeConfigDescriptor(b)
			if c == OK && (d.Value != 7 || d.NumInterfaces != 1) {
				t.Fatalf("config fields lost: %#v", d)
			}
			return c
		}},
		{9, func(b []byte) Code {
			return (InterfaceDescriptor{Number: 3, Alternate: 2, NumEndpoints: 1, Class: 0xff}).MarshalTo(
				b,
			)
		}, func(b []byte) Code {
			d, c := DecodeInterfaceDescriptor(b)
			if c == OK &&
				(d.Number != 3 || d.Alternate != 2 || d.NumEndpoints != 1) {
				t.Fatalf("interface fields lost: %#v", d)
			}
			return c
		}},
		{7, func(b []byte) Code {
			return (EndpointDescriptor{Address: 0x83, Attributes: 3, MaxPacketSize: 0x1400, Interval: 1}).MarshalTo(
				b,
			)
		}, func(b []byte) Code {
			d, c := DecodeEndpointDescriptor(b)
			if c == OK && (d.Address != 0x83 || d.MaxPacketSize != 0x1400) {
				t.Fatalf("endpoint fields lost: %#v", d)
			}
			return c
		}},
		{8, func(b []byte) Code {
			return (InterfaceAssociationDescriptor{FirstInterface: 4, InterfaceCount: 2, FunctionClass: 2}).MarshalTo(
				b,
			)
		}, func(b []byte) Code {
			d, c := DecodeInterfaceAssociationDescriptor(b)
			if c == OK &&
				(d.FirstInterface != 4 || d.InterfaceCount != 2 || d.FunctionClass != 2) {
				t.Fatalf("IAD fields lost: %#v", d)
			}
			return c
		}},
	}
	for _, x := range devices {
		b := make([]byte, x.size)
		if c := x.enc(b); c != OK {
			t.Fatal(c)
		}
		if c := x.dec(b); c != OK {
			t.Fatal(c)
		}
		if c := x.enc(b[:x.size-1]); c != ShortBuffer {
			t.Fatalf("length %d short encoding: %v", x.size, c)
		}
	}
	q := make([]byte, 10)
	if c := (DeviceQualifierDescriptor{}).MarshalTo(q); c != OK {
		t.Fatal(c)
	}
	q[9] = 1
	if _, c := DecodeDeviceQualifierDescriptor(q); c != Malformed {
		t.Fatalf("nonzero qualifier reserved byte accepted: %v", c)
	}
}

func appendWire(
	t *testing.T,
	d interface{ MarshalTo([]byte) Code },
	n int,
	b []byte,
) []byte {
	t.Helper()
	tmp := make([]byte, n)
	if c := d.MarshalTo(tmp); c != OK {
		t.Fatal(c)
	}
	return append(b, tmp...)
}

func sampleConfig(t *testing.T, firstMPS uint16, trailing bool) []byte {
	t.Helper()
	b := make([]byte, 9)
	_ = (ConfigDescriptor{NumInterfaces: 2, Value: 9, Attributes: 0x80}).MarshalTo(
		b,
	)
	b = appendWire(
		t,
		InterfaceAssociationDescriptor{
			FirstInterface: 0,
			InterfaceCount: 2,
			FunctionClass:  2,
		},
		8,
		b,
	)
	b = appendWire(
		t,
		InterfaceDescriptor{Number: 0, Alternate: 0, NumEndpoints: 1},
		9,
		b,
	)
	b = appendWire(
		t,
		EndpointDescriptor{
			Address:       0x81,
			Attributes:    3,
			MaxPacketSize: firstMPS,
			Interval:      1,
		},
		7,
		b,
	)
	// Unknown class-specific data is preserved and does not disturb topology.
	b = append(b, 3, 0x24, 0x55)
	b = appendWire(
		t,
		InterfaceDescriptor{Number: 0, Alternate: 1, NumEndpoints: 1},
		9,
		b,
	)
	b = appendWire(
		t,
		EndpointDescriptor{
			Address:       0x81,
			Attributes:    1,
			MaxPacketSize: 192,
			Interval:      1,
		},
		7,
		b,
	)
	b = appendWire(t, InterfaceDescriptor{Number: 1, Alternate: 0}, 9, b)
	desc, _ := DecodeConfigDescriptor(b)
	desc.TotalLength = uint16(len(b))
	_ = desc.MarshalTo(b[:9])
	if trailing {
		b = append(b, 0xa5, 0x5a)
	}
	return b
}

func TestConfigViewRetainsUnknownsAlternatesAndAssociations(t *testing.T) {
	b := sampleConfig(t, 64, true)
	v, c := ParseConfig(b, Full)
	if c != OK {
		t.Fatal(c)
	}
	if v.Value() != 9 || v.Descriptor().NumInterfaces != 2 ||
		v.InterfaceCount(0) != 2 ||
		v.Interfaces() != 2 {
		t.Fatalf("config summary incorrect: %#v", v.Descriptor())
	}
	if len(v.Trailing()) != 2 || v.Trailing()[0] != 0xa5 {
		t.Fatalf("trailing bytes not preserved: %x", v.Trailing())
	}
	a, ok := v.ResolveIAD(1)
	if !ok || a.FirstInterface != 0 || a.InterfaceCount != 2 {
		t.Fatalf("IAD resolution: %#v %v", a, ok)
	}
	alt, ok := v.Interface(0, 1)
	if !ok || alt.Alternate != 1 {
		t.Fatalf("alternate missing: %#v", alt)
	}
	ep, ok := v.Endpoint(0, 1, 0)
	if !ok || ep.Address != 0x81 || ep.TransferType() != Isochronous {
		t.Fatalf("alternate endpoint: %#v", ep)
	}
	if got, ok := v.InterfaceAt(
		2,
	); !ok || got.Number != 1 ||
		got.Alternate != 0 {
		t.Fatalf("interface ordinal lookup: %#v %v", got, ok)
	}
	it := NewDescriptorIter(v.Raw())
	seen := false
	for {
		d, ok, c := it.Next()
		if c != OK {
			t.Fatal(c)
		}
		if !ok {
			break
		}
		if d.Type == 0x24 && string(d.Raw) == string([]byte{3, 0x24, 0x55}) {
			seen = true
		}
	}
	if !seen {
		t.Fatal("unknown raw descriptor not retained in stream")
	}
	if c := ValidateGeneratedConfig(b, Full); c != Malformed {
		t.Fatalf("generated image accepted bytes beyond total length: %v", c)
	}
}

func TestConfigurationCompletenessAndActiveEndpointRules(t *testing.T) {
	b := sampleConfig(t, 64, false)
	if _, c := ParseConfig(b[:len(b)-1], Full); c != ShortBuffer {
		t.Fatalf("truncated image: %v", c)
	}
	broken := append([]byte(nil), b...)
	broken[0] = 1
	if _, c := ParseConfig(broken, Full); c != Malformed {
		t.Fatalf("bad first descriptor accepted: %v", c)
	}
	// A non-default alternate may reuse its own interface's active address.
	if c := ValidateGeneratedConfig(b, Full); c != OK {
		t.Fatalf("legal alternate endpoint reuse rejected: %v", c)
	}
	// Reusing endpoint 1 IN in another simultaneously active interface is
	// invalid.
	collision := append([]byte(nil), b...)
	off := len(collision) - 9
	collision[off+4] = 1
	collision = appendWire(
		t,
		EndpointDescriptor{
			Address:       0x81,
			Attributes:    3,
			MaxPacketSize: 64,
			Interval:      1,
		},
		7,
		collision,
	)
	d, _ := DecodeConfigDescriptor(collision)
	d.TotalLength = uint16(len(collision))
	_ = d.MarshalTo(collision[:9])
	if c := ValidateGeneratedConfig(collision, Full); c != Malformed {
		t.Fatalf("active endpoint collision accepted: %v", c)
	}
}

func TestEndpointSpeedAndDefaultAlternateLimits(t *testing.T) {
	endpoint := func(speed Speed, typ uint8, mps uint16, interval, alt uint8) Code {
		return validateEndpoint(
			EndpointDescriptor{
				Address:       0x81,
				Attributes:    typ,
				MaxPacketSize: mps,
				Interval:      interval,
			},
			speed,
			alt,
		)
	}
	cases := []struct {
		s       Speed
		typ     uint8
		mps     uint16
		iv, alt uint8
		want    Code
	}{
		{Low, 3, 8, 10, 0, OK},
		{Low, 3, 9, 10, 0, Malformed},
		{Full, 2, 64, 0, 0, OK},
		{Full, 2, 65, 0, 0, Malformed},
		{Full, 1, 1023, 16, 1, OK},
		{Full, 1, 1024, 16, 1, Malformed},
		{High, 2, 512, 0, 0, OK},
		{High, 2, 513, 0, 0, Malformed},
		{High, 3, 64, 1, 0, OK},
		{High, 3, 65, 1, 0, Malformed},
		{High, 3, 1024, 1, 1, OK},
		{High, 1, 0x1400, 1, 1, OK},
		{High, 1, 0x1400, 2, 1, Malformed},
		{High, 1, 0x2000 | 64, 1, 1, Malformed},
		{Full, 1, 0, 1, 0, OK},
		{Full, 1, 0, 1, 1, Malformed},
	}
	for _, x := range cases {
		if got := endpoint(x.s, x.typ, x.mps, x.iv, x.alt); got != x.want {
			t.Errorf(
				"speed %v type %d mps %#x interval %d alt %d: %v want %v",
				x.s,
				x.typ,
				x.mps,
				x.iv,
				x.alt,
				got,
				x.want,
			)
		}
	}
}

func TestDescriptorIteratorRejectsBrokenLength(t *testing.T) {
	for _, b := range [][]byte{{1, 4}, {3, 4}, {4, 4, 1}, {2}} {
		it := NewDescriptorIter(b)
		if _, _, c := it.Next(); c != Malformed {
			t.Errorf("%v returned %v", b, c)
		}
	}
}
