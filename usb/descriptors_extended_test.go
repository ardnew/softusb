package usb

import "testing"

func TestOtherSpeedConfigurationRoundTrip(t *testing.T) {
	b := make([]byte, 18)
	d := ConfigDescriptor{
		TotalLength:   18,
		NumInterfaces: 1,
		Value:         23,
		Attributes:    0x80,
		StringIndex:   7,
	}
	if c := d.MarshalOtherSpeedTo(b); c != OK {
		t.Fatal(c)
	}
	if c := (InterfaceDescriptor{Number: 4}).MarshalTo(b[9:]); c != OK {
		t.Fatal(c)
	}
	v, c := ParseConfig(b, High)
	if c != OK {
		t.Fatal(c)
	}
	if v.DescriptorType() != DescriptorOtherSpeedConfiguration ||
		v.Value() != 23 ||
		v.Speed() != High ||
		v.Descriptor().StringIndex != 7 {
		t.Fatalf(
			"other-speed identity lost: type=%d val=%d speed=%d",
			v.DescriptorType(),
			v.Value(),
			v.Speed(),
		)
	}
	if _, c := DecodeConfigDescriptor(b); c != Malformed {
		t.Fatalf("standard decoder accepted type 7: %v", c)
	}
	if got, c := DecodeOtherSpeedConfigDescriptor(
		b,
	); c != OK ||
		got.Value != 23 {
		t.Fatalf("type 7 decode: %#v %v", got, c)
	}
	if c := ValidateGeneratedConfig(b, High); c != OK {
		t.Fatalf("generated other-speed image rejected: %v", c)
	}
}

func TestTolerantParserSkipsKnownAndUnknownFutureExtensions(t *testing.T) {
	configHeaderExtension := []byte{
		10,
		DescriptorConfiguration,
		19,
		0,
		1,
		4,
		0,
		0x80,
		25,
		0xee,
		9,
		DescriptorInterface,
		0,
		0,
		0,
		0,
		0,
		0,
		0,
	}
	v, c := ParseConfig(configHeaderExtension, Full)
	if c != OK {
		t.Fatalf("future config-header extension rejected: %v", c)
	}
	if _, ok := v.Interface(0, 0); !ok {
		t.Fatal("parser treated config extension byte as a descriptor")
	}
	if c := ValidateGeneratedConfig(
		configHeaderExtension,
		Full,
	); c != Malformed {
		t.Fatalf("generated image accepted extended config header: %v", c)
	}
	interfaceExtension := []byte{
		9,
		DescriptorConfiguration,
		19,
		0,
		1,
		4,
		0,
		0x80,
		25,
		10,
		DescriptorInterface,
		0,
		0,
		0,
		0,
		0,
		0,
		0,
		0xee,
	}
	v, c = ParseConfig(interfaceExtension, Full)
	if c != OK {
		t.Fatalf("future interface extension rejected: %v", c)
	}
	got, ok := v.Interface(0, 0)
	if !ok || got.Number != 0 {
		t.Fatalf("interface prefix not decoded: %#v %v", got, ok)
	}
	it := NewDescriptorIter(v.Raw()[9:])
	desc, ok, c := it.Next()
	if c != OK || !ok || len(desc.Raw) != 10 || desc.Raw[9] != 0xee {
		t.Fatalf(
			"extended raw descriptor not preserved: %#v %v %v",
			desc,
			ok,
			c,
		)
	}
	if c := ValidateGeneratedConfig(interfaceExtension, Full); c != Malformed {
		t.Fatalf("strict image accepted extended known descriptor: %v", c)
	}
}

func TestZeroConfigViewQueriesAreSafe(t *testing.T) {
	var v ConfigView
	if v.Speed() != 0 || v.Value() != 0 || v.DescriptorType() != 0 ||
		v.Interfaces() != 0 ||
		len(v.Raw()) != 0 ||
		len(v.Trailing()) != 0 {
		t.Fatal("zero view returned unexpected metadata")
	}
	if _, ok := v.Interface(0, 0); ok {
		t.Fatal("zero view has an interface")
	}
	if v.InterfaceCount(0) != 0 || v.EndpointCount(0, 0) != 0 {
		t.Fatal("zero view has endpoints or alternates")
	}
	if _, ok := v.InterfaceAt(0); ok {
		t.Fatal("zero view has an interface ordinal")
	}
	if _, ok := v.Endpoint(0, 0, 0); ok {
		t.Fatal("zero view has an endpoint")
	}
	if _, ok := v.IADAt(0); ok {
		t.Fatal("zero view has an IAD")
	}
	if _, ok := v.ResolveIAD(0); ok {
		t.Fatal("zero view resolves an IAD")
	}
}

func TestAlternateCountCoversAllByteValues(t *testing.T) {
	b := make([]byte, 9+256*9)
	_ = (ConfigDescriptor{TotalLength: uint16(len(b)), NumInterfaces: 1, Value: 1, Attributes: 0x80}).MarshalTo(
		b,
	)
	for alt := 0; alt < 256; alt++ {
		_ = (InterfaceDescriptor{Number: 0, Alternate: uint8(alt)}).MarshalTo(
			b[9+alt*9:],
		)
	}
	v, c := ParseConfig(b, Full)
	if c != OK {
		t.Fatal(c)
	}
	if n := v.InterfaceCount(0); n != 256 {
		t.Fatalf("alternate count = %d", n)
	}
	last, ok := v.InterfaceAt(255)
	if !ok || last.Alternate != 255 {
		t.Fatalf("last alternate = %#v, %v", last, ok)
	}
}

func TestInterfaceDefaultAfterOrdinal255IsTracked(t *testing.T) {
	b := make([]byte, 9+257*9)
	if c := (ConfigDescriptor{
		TotalLength:   uint16(len(b)),
		NumInterfaces: 2,
		Value:         1,
		Attributes:    0x80,
	}).MarshalTo(b); c != OK {
		t.Fatal(c)
	}
	for alt := range 256 {
		if c := (InterfaceDescriptor{
			Number: 0, Alternate: uint8(alt),
		}).MarshalTo(b[9+alt*9:]); c != OK {
			t.Fatal(c)
		}
	}
	if c := (InterfaceDescriptor{Number: 1}).MarshalTo(b[9+256*9:]); c != OK {
		t.Fatal(c)
	}
	if c := ValidateGeneratedConfig(b, Full); c != OK {
		t.Fatalf("late default alternate rejected: %v", c)
	}
	v, c := ParseConfig(b, Full)
	if c != OK {
		t.Fatal(c)
	}
	last, ok := v.InterfaceAt(256)
	if !ok || last.Number != 1 || last.Alternate != 0 {
		t.Fatalf("interface after ordinal 255 = %+v, %v", last, ok)
	}
}

func TestDeviceEP0PacketSizeValidation(t *testing.T) {
	valid := []struct {
		speed Speed
		mps   uint8
	}{{Low, 8}, {Full, 8}, {Full, 16}, {Full, 32}, {Full, 64}, {High, 64}}
	for _, x := range valid {
		d := DeviceDescriptor{MaxPacketSize0: x.mps, NumConfigurations: 1}
		if c := ValidateDeviceDescriptor(d, x.speed); c != OK {
			t.Errorf("device speed %v mps %d: %v", x.speed, x.mps, c)
		}
	}
	for _, x := range []struct {
		speed Speed
		mps   uint8
	}{{Low, 16}, {Full, 9}, {High, 32}} {
		d := DeviceDescriptor{MaxPacketSize0: x.mps, NumConfigurations: 1}
		if c := ValidateDeviceDescriptor(d, x.speed); c != Malformed {
			t.Errorf("invalid device speed %v mps %d: %v", x.speed, x.mps, c)
		}
	}
	if c := ValidateDeviceDescriptor(
		DeviceDescriptor{MaxPacketSize0: 64},
		High,
	); c != Malformed {
		t.Fatalf("zero configurations accepted: %v", c)
	}
	q := DeviceQualifierDescriptor{MaxPacketSize0: 64, NumConfigurations: 1}
	if c := ValidateDeviceQualifierDescriptor(q, High); c != OK {
		t.Fatal(c)
	}
	q.MaxPacketSize0 = 32
	if c := ValidateDeviceQualifierDescriptor(q, High); c != Malformed {
		t.Fatalf("invalid HS qualifier EP0 accepted: %v", c)
	}
	if c := ValidateDeviceQualifierDescriptor(q, Low); c != Unsupported {
		t.Fatalf("LS qualifier accepted: %v", c)
	}
}

func TestEndpointCollisionAcrossAnyActiveAlternatePair(t *testing.T) {
	b := make([]byte, 9)
	_ = (ConfigDescriptor{NumInterfaces: 2, Value: 1, Attributes: 0x80}).MarshalTo(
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
			Address:       0x82,
			Attributes:    3,
			MaxPacketSize: 64,
			Interval:      1,
		},
		7,
		b,
	)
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
			Attributes:    3,
			MaxPacketSize: 64,
			Interval:      1,
		},
		7,
		b,
	)
	b = appendWire(t, InterfaceDescriptor{Number: 1, Alternate: 0}, 9, b)
	b = appendWire(
		t,
		InterfaceDescriptor{Number: 1, Alternate: 1, NumEndpoints: 1},
		9,
		b,
	)
	b = appendWire(
		t,
		EndpointDescriptor{
			Address:       0x81,
			Attributes:    3,
			MaxPacketSize: 64,
			Interval:      1,
		},
		7,
		b,
	)
	d, _ := DecodeConfigDescriptor(b)
	d.TotalLength = uint16(len(b))
	_ = d.MarshalTo(b[:9])
	if _, c := ParseConfig(b, Full); c != Malformed {
		t.Fatalf(
			"address reused by simultaneously selectable alternates was accepted: %v",
			c,
		)
	}
}
