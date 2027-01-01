package usb

// Standard USB descriptor type values.
const (
	DescriptorDevice                  uint8 = 1
	DescriptorConfiguration           uint8 = 2
	DescriptorString                  uint8 = 3
	DescriptorInterface               uint8 = 4
	DescriptorEndpoint                uint8 = 5
	DescriptorDeviceQualifier         uint8 = 6
	DescriptorOtherSpeedConfiguration uint8 = 7
	DescriptorInterfaceAssociation    uint8 = 11
	DescriptorBOS                     uint8 = 15
	DescriptorDeviceCapability        uint8 = 16

	// Device capability types inside a BOS descriptor.
	CapabilityPlatform uint8 = 5
)

// Descriptor is a borrowed raw descriptor. Raw aliases the input buffer and is
// valid only while that buffer remains unchanged and reachable.
type Descriptor struct {
	Type   uint8
	Raw    []byte
	Offset int
}

// DescriptorIter walks a bounded descriptor stream without allocating.
type DescriptorIter struct {
	data   []byte
	offset int
}

func NewDescriptorIter(
	data []byte,
) DescriptorIter {
	return DescriptorIter{data: data}
}

// Next returns the next descriptor, false at end, or [Malformed] for an invalid
// length. A descriptor length must include its two-byte header.
func (it *DescriptorIter) Next() (Descriptor, bool, Code) {
	if it.offset == len(it.data) {
		return Descriptor{}, false, OK
	}
	if it.offset > len(it.data) || len(it.data)-it.offset < 2 {
		return Descriptor{}, false, Malformed
	}
	n := int(it.data[it.offset])
	if n < 2 || n > len(it.data)-it.offset {
		return Descriptor{}, false, Malformed
	}
	start := it.offset
	it.offset += n
	raw := it.data[start:it.offset]
	return Descriptor{Type: raw[1], Raw: raw, Offset: start}, true, OK
}

func checkDescriptor(b []byte, minLength int, descriptorType uint8) Code {
	if len(b) < 2 {
		return ShortBuffer
	}
	if int(b[0]) < minLength || b[1] != descriptorType {
		return Malformed
	}
	if len(b) < int(b[0]) {
		return ShortBuffer
	}
	return OK
}

// DeviceDescriptor is the fixed USB device descriptor (18 bytes).
type DeviceDescriptor struct {
	USB               uint16
	Class             uint8
	Subclass          uint8
	Protocol          uint8
	MaxPacketSize0    uint8
	VendorID          uint16
	ProductID         uint16
	Device            uint16
	Manufacturer      uint8
	Product           uint8
	SerialNumber      uint8
	NumConfigurations uint8
}

func (d DeviceDescriptor) MarshalTo(dst []byte) Code {
	if len(dst) < 18 {
		return ShortBuffer
	}
	dst[0], dst[1] = 18, DescriptorDevice
	put16(dst[2:4], d.USB)
	dst[4], dst[5], dst[6], dst[7] = d.Class, d.Subclass, d.Protocol, d.MaxPacketSize0
	put16(dst[8:10], d.VendorID)
	put16(dst[10:12], d.ProductID)
	put16(dst[12:14], d.Device)
	dst[14], dst[15], dst[16], dst[17] = d.Manufacturer, d.Product, d.SerialNumber, d.NumConfigurations
	return OK
}

func DecodeDeviceDescriptor(b []byte) (DeviceDescriptor, Code) {
	if c := checkDescriptor(b, 18, DescriptorDevice); c != OK {
		return DeviceDescriptor{}, c
	}
	return DeviceDescriptor{
		USB:               get16(b[2:4]),
		Class:             b[4],
		Subclass:          b[5],
		Protocol:          b[6],
		MaxPacketSize0:    b[7],
		VendorID:          get16(b[8:10]),
		ProductID:         get16(b[10:12]),
		Device:            get16(b[12:14]),
		Manufacturer:      b[14],
		Product:           b[15],
		SerialNumber:      b[16],
		NumConfigurations: b[17],
	}, OK
}

// DeviceQualifierDescriptor is the fixed USB 2.0 qualifier descriptor (10
// bytes).
type DeviceQualifierDescriptor struct {
	USB                                                          uint16
	Class, Subclass, Protocol, MaxPacketSize0, NumConfigurations uint8
}

func (d DeviceQualifierDescriptor) MarshalTo(dst []byte) Code {
	if len(dst) < 10 {
		return ShortBuffer
	}
	dst[0], dst[1] = 10, DescriptorDeviceQualifier
	put16(dst[2:4], d.USB)
	dst[4], dst[5], dst[6], dst[7], dst[8] = d.Class, d.Subclass, d.Protocol, d.MaxPacketSize0, d.NumConfigurations
	dst[9] = 0
	return OK
}

func DecodeDeviceQualifierDescriptor(
	b []byte,
) (DeviceQualifierDescriptor, Code) {
	if c := checkDescriptor(b, 10, DescriptorDeviceQualifier); c != OK {
		return DeviceQualifierDescriptor{}, c
	}
	if b[9] != 0 {
		return DeviceQualifierDescriptor{}, Malformed
	}
	return DeviceQualifierDescriptor{
		USB:               get16(b[2:4]),
		Class:             b[4],
		Subclass:          b[5],
		Protocol:          b[6],
		MaxPacketSize0:    b[7],
		NumConfigurations: b[8],
	}, OK
}

// ValidateDeviceDescriptor checks the speed-specific EP0 packet size and
// requires
// at least one configuration. It does not inspect configuration references.
func ValidateDeviceDescriptor(d DeviceDescriptor, speed Speed) Code {
	if d.NumConfigurations == 0 {
		return Malformed
	}
	return validateEP0PacketSize(d.MaxPacketSize0, speed)
}

// ValidateDeviceQualifierDescriptor validates a USB2 qualifier for its
// represented
// speed. Qualifiers are not valid for Low-Speed devices.
func ValidateDeviceQualifierDescriptor(
	d DeviceQualifierDescriptor,
	speed Speed,
) Code {
	if d.NumConfigurations == 0 {
		return Malformed
	}
	if speed != Full && speed != High {
		return Unsupported
	}
	return validateEP0PacketSize(d.MaxPacketSize0, speed)
}

func validateEP0PacketSize(mps uint8, speed Speed) Code {
	switch speed {
	case Low:
		if mps != 8 {
			return Malformed
		}
	case Full:
		if mps != 8 && mps != 16 && mps != 32 && mps != 64 {
			return Malformed
		}
	case High:
		if mps != 64 {
			return Malformed
		}
	default:
		return Unsupported
	}
	return OK
}

// ConfigDescriptor is the nine-byte configuration descriptor. TotalLength is
// wire wTotalLength; its enumeration index is external collection metadata.
type ConfigDescriptor struct {
	TotalLength   uint16
	NumInterfaces uint8
	Value         uint8
	StringIndex   uint8
	Attributes    uint8
	MaxPower      uint8
}

func (d ConfigDescriptor) MarshalTo(dst []byte) Code {
	return d.marshalTo(dst, DescriptorConfiguration)
}

// MarshalOtherSpeedTo encodes the same fields with the other-speed descriptor
// type.
func (d ConfigDescriptor) MarshalOtherSpeedTo(dst []byte) Code {
	return d.marshalTo(dst, DescriptorOtherSpeedConfiguration)
}

func (d ConfigDescriptor) marshalTo(dst []byte, descriptorType uint8) Code {
	if len(dst) < 9 {
		return ShortBuffer
	}
	dst[0], dst[1] = 9, descriptorType
	put16(dst[2:4], d.TotalLength)
	dst[4], dst[5], dst[6], dst[7], dst[8] = d.NumInterfaces, d.Value, d.StringIndex, d.Attributes, d.MaxPower
	return OK
}

func DecodeConfigDescriptor(b []byte) (ConfigDescriptor, Code) {
	return decodeConfigDescriptor(b, DescriptorConfiguration)
}

// DecodeOtherSpeedConfigDescriptor decodes a descriptor of type 7.
func DecodeOtherSpeedConfigDescriptor(b []byte) (ConfigDescriptor, Code) {
	return decodeConfigDescriptor(b, DescriptorOtherSpeedConfiguration)
}

func decodeConfigDescriptor(
	b []byte,
	descriptorType uint8,
) (ConfigDescriptor, Code) {
	if c := checkDescriptor(b, 9, descriptorType); c != OK {
		return ConfigDescriptor{}, c
	}
	return ConfigDescriptor{
		TotalLength:   get16(b[2:4]),
		NumInterfaces: b[4],
		Value:         b[5],
		StringIndex:   b[6],
		Attributes:    b[7],
		MaxPower:      b[8],
	}, OK
}

// InterfaceDescriptor is the nine-byte interface descriptor.
type InterfaceDescriptor struct {
	Number, Alternate                      uint8
	NumEndpoints                           uint8
	Class, Subclass, Protocol, StringIndex uint8
}

func (d InterfaceDescriptor) MarshalTo(dst []byte) Code {
	if len(dst) < 9 {
		return ShortBuffer
	}
	dst[0], dst[1], dst[2], dst[3] =
		9, DescriptorInterface, d.Number, d.Alternate
	dst[4], dst[5], dst[6], dst[7], dst[8] =
		d.NumEndpoints, d.Class, d.Subclass, d.Protocol, d.StringIndex
	return OK
}

func DecodeInterfaceDescriptor(b []byte) (InterfaceDescriptor, Code) {
	if c := checkDescriptor(b, 9, DescriptorInterface); c != OK {
		return InterfaceDescriptor{}, c
	}
	return InterfaceDescriptor{
		Number:       b[2],
		Alternate:    b[3],
		NumEndpoints: b[4],
		Class:        b[5],
		Subclass:     b[6],
		Protocol:     b[7],
		StringIndex:  b[8],
	}, OK
}

// EndpointDescriptor is the seven-byte endpoint descriptor. MaxPacketSize
// includes the HS transactions-per-microframe bits exactly as encoded on wire.
type EndpointDescriptor struct {
	Address       EndpointAddress
	Attributes    uint8
	MaxPacketSize uint16
	Interval      uint8
}

func (d EndpointDescriptor) TransferType() TransferType { return TransferType(d.Attributes & 3) }
func (d EndpointDescriptor) MarshalTo(dst []byte) Code {
	if len(dst) < 7 {
		return ShortBuffer
	}
	dst[0], dst[1], dst[2], dst[3] = 7, DescriptorEndpoint, uint8(
		d.Address,
	), d.Attributes
	put16(dst[4:6], d.MaxPacketSize)
	dst[6] = d.Interval
	return OK
}

func DecodeEndpointDescriptor(b []byte) (EndpointDescriptor, Code) {
	if c := checkDescriptor(b, 7, DescriptorEndpoint); c != OK {
		return EndpointDescriptor{}, c
	}
	return EndpointDescriptor{
		Address:       EndpointAddress(b[2]),
		Attributes:    b[3],
		MaxPacketSize: get16(b[4:6]),
		Interval:      b[6],
	}, OK
}

// InterfaceAssociationDescriptor describes a contiguous function interface
// range.
type InterfaceAssociationDescriptor struct {
	FirstInterface, InterfaceCount                                 uint8
	FunctionClass, FunctionSubclass, FunctionProtocol, StringIndex uint8
}

func (d InterfaceAssociationDescriptor) MarshalTo(dst []byte) Code {
	if len(dst) < 8 {
		return ShortBuffer
	}
	dst[0], dst[1], dst[2], dst[3] = 8, DescriptorInterfaceAssociation, d.FirstInterface, d.InterfaceCount
	dst[4], dst[5], dst[6], dst[7] = d.FunctionClass, d.FunctionSubclass, d.FunctionProtocol, d.StringIndex
	return OK
}

func DecodeInterfaceAssociationDescriptor(
	b []byte,
) (InterfaceAssociationDescriptor, Code) {
	if c := checkDescriptor(b, 8, DescriptorInterfaceAssociation); c != OK {
		return InterfaceAssociationDescriptor{}, c
	}
	return InterfaceAssociationDescriptor{
		FirstInterface:   b[2],
		InterfaceCount:   b[3],
		FunctionClass:    b[4],
		FunctionSubclass: b[5],
		FunctionProtocol: b[6],
		StringIndex:      b[7],
	}, OK
}

// ConfigView borrows a complete configuration descriptor image. The caller
// must keep the input alive and immutable for the view's lifetime. Bytes after
// wTotalLength are retained as Trailing, but are not part of the descriptor
// tree.
type ConfigView struct {
	data      []byte
	headerLen int
	speed     Speed
	head      ConfigDescriptor
	trailing  []byte
}

// ParseConfig parses a complete configuration, preserving unknown descriptors
// and bytes beyond wTotalLength. Enumeration index is external; Value is the
// descriptor's bConfigurationValue.
func ParseConfig(data []byte, speed Speed) (ConfigView, Code) {
	if len(data) < 2 {
		return ConfigView{}, ShortBuffer
	}
	var h ConfigDescriptor
	var c Code
	switch data[1] {
	case DescriptorConfiguration:
		h, c = DecodeConfigDescriptor(data)
	case DescriptorOtherSpeedConfiguration:
		h, c = DecodeOtherSpeedConfigDescriptor(data)
	default:
		return ConfigView{}, Malformed
	}
	if c != OK {
		return ConfigView{}, c
	}
	headerLen := int(data[0])
	if h.TotalLength < uint16(headerLen) {
		return ConfigView{}, Malformed
	}
	if int(h.TotalLength) > len(data) {
		return ConfigView{}, ShortBuffer
	}
	v := ConfigView{
		data:      data[:h.TotalLength],
		headerLen: headerLen,
		speed:     speed,
		head:      h,
		trailing:  data[h.TotalLength:],
	}
	if c := validateConfigTree(v, false); c != OK {
		return ConfigView{}, c
	}
	return v, OK
}
func (v ConfigView) Speed() Speed                 { return v.speed }
func (v ConfigView) Value() uint8                 { return v.head.Value }
func (v ConfigView) Descriptor() ConfigDescriptor { return v.head }
func (v ConfigView) Trailing() []byte             { return v.trailing }
func (v ConfigView) DescriptorType() uint8 {
	if len(v.data) < 2 {
		return 0
	}
	return v.data[1]
}

func (v ConfigView) descriptorBytes() []byte {
	if v.headerLen < 9 || len(v.data) < v.headerLen {
		return nil
	}
	return v.data[v.headerLen:]
}
func (v ConfigView) Raw() []byte { return v.data }

// Interfaces returns the descriptor's distinct interface count, excluding
// additional alternate-setting descriptors.
func (v ConfigView) Interfaces() uint8 { return v.head.NumInterfaces }

// Interface returns a decoded interface alternate setting.
func (v ConfigView) Interface(
	number, alternate uint8,
) (InterfaceDescriptor, bool) {
	it := NewDescriptorIter(v.descriptorBytes())
	for {
		d, ok, c := it.Next()
		if c != OK || !ok {
			return InterfaceDescriptor{}, false
		}
		if d.Type == DescriptorInterface {
			x, e := DecodeInterfaceDescriptor(d.Raw)
			if e == OK && x.Number == number && x.Alternate == alternate {
				return x, true
			}
		}
	}
}

// InterfaceCount returns the number of alternate settings for one interface.
func (v ConfigView) InterfaceCount(number uint8) uint16 {
	var n uint16
	it := NewDescriptorIter(v.descriptorBytes())
	for {
		d, ok, c := it.Next()
		if c != OK || !ok {
			return n
		}
		if d.Type == DescriptorInterface && len(d.Raw) >= 4 &&
			d.Raw[2] == number {
			n++
		}
	}
}

// InterfaceAt returns an alternate descriptor by descriptor-order ordinal.
func (v ConfigView) InterfaceAt(ordinal uint16) (InterfaceDescriptor, bool) {
	it := NewDescriptorIter(v.descriptorBytes())
	var n uint16
	for {
		d, ok, c := it.Next()
		if c != OK || !ok {
			return InterfaceDescriptor{}, false
		}
		if d.Type == DescriptorInterface {
			if n == ordinal {
				x, e := DecodeInterfaceDescriptor(d.Raw)
				return x, e == OK
			}
			n++
		}
	}
}

func (v ConfigView) EndpointCount(number, alternate uint8) uint8 {
	x, ok := v.Interface(number, alternate)
	if !ok {
		return 0
	}
	return x.NumEndpoints
}

// Endpoint returns endpoint ordinal within an alternate setting.
func (v ConfigView) Endpoint(
	number, alternate, ordinal uint8,
) (EndpointDescriptor, bool) {
	it := NewDescriptorIter(v.descriptorBytes())
	cur, seen := false, uint8(0)
	for {
		d, ok, c := it.Next()
		if c != OK || !ok {
			return EndpointDescriptor{}, false
		}
		switch d.Type {
		case DescriptorInterface:
			if len(d.Raw) >= 4 {
				cur = d.Raw[2] == number && d.Raw[3] == alternate
				seen = 0
			}
		case DescriptorEndpoint:
			if cur {
				if seen == ordinal {
					x, e := DecodeEndpointDescriptor(d.Raw)
					return x, e == OK
				}
				seen++
			}
		}
	}
}

// IADAt returns the IAD at ordinal in descriptor order.
func (v ConfigView) IADAt(
	ordinal uint16,
) (InterfaceAssociationDescriptor, bool) {
	it := NewDescriptorIter(v.descriptorBytes())
	var n uint16
	for {
		d, ok, c := it.Next()
		if c != OK || !ok {
			return InterfaceAssociationDescriptor{}, false
		}
		if d.Type == DescriptorInterfaceAssociation {
			if n == ordinal {
				x, e := DecodeInterfaceAssociationDescriptor(d.Raw)
				return x, e == OK
			}
			n++
		}
	}
}

// ResolveIAD finds the association covering interfaceNumber.
func (v ConfigView) ResolveIAD(
	interfaceNumber uint8,
) (InterfaceAssociationDescriptor, bool) {
	it := NewDescriptorIter(v.descriptorBytes())
	for {
		d, ok, c := it.Next()
		if c != OK || !ok {
			return InterfaceAssociationDescriptor{}, false
		}
		if d.Type == DescriptorInterfaceAssociation {
			x, e := DecodeInterfaceAssociationDescriptor(d.Raw)
			if e == OK && interfaceNumber >= x.FirstInterface &&
				uint16(
					interfaceNumber,
				) < uint16(
					x.FirstInterface,
				)+uint16(
					x.InterfaceCount,
				) {
				return x, true
			}
		}
	}
}

// ValidateGeneratedConfig applies strict generated-image checks.
func ValidateGeneratedConfig(data []byte, speed Speed) Code {
	v, c := ParseConfig(data, speed)
	if c != OK {
		return c
	}
	if len(v.trailing) != 0 {
		return Malformed
	}
	return validateConfigTree(v, true)
}

func endpointConflictBefore(
	data []byte,
	target InterfaceDescriptor,
	address EndpointAddress,
) bool {
	it := NewDescriptorIter(data)
	var iface InterfaceDescriptor
	haveInterface := false
	for {
		d, ok, c := it.Next()
		if c != OK || !ok {
			return false
		}
		switch d.Type {
		case DescriptorInterface:
			iface, _ = DecodeInterfaceDescriptor(d.Raw)
			haveInterface = true
		case DescriptorEndpoint:
			if !haveInterface {
				continue
			}
			e, c := DecodeEndpointDescriptor(d.Raw)
			if c == OK && e.Address == address &&
				(iface.Number != target.Number || iface.Alternate == target.Alternate) {
				return true
			}
		}
	}
}

func validateConfigTree(v ConfigView, strict bool) Code {
	if v.speed < Low || v.speed > High {
		return Unsupported
	}
	if v.headerLen < 9 || len(v.data) < v.headerLen ||
		strict && v.headerLen != 9 {
		return Malformed
	}
	if v.head.Value == 0 {
		return Malformed
	}
	if v.head.Attributes&0x80 == 0 || v.head.Attributes&0x1f != 0 {
		return Malformed
	}
	interfaces := uint16(0)
	var seenNumbers [256]bool
	var seenAlternates [256][32]byte
	var endpointCounts [256]uint8
	var haveInterface bool
	var current InterfaceDescriptor
	iadStarted := [256]bool{}
	it := NewDescriptorIter(v.descriptorBytes())
	for {
		d, ok, c := it.Next()
		if c != OK {
			return c
		}
		if !ok {
			break
		}
		switch d.Type {
		case DescriptorInterface:
			if len(d.Raw) < 9 || strict && len(d.Raw) != 9 {
				return Malformed
			}
			if haveInterface &&
				endpointCounts[current.Number] != current.NumEndpoints {
				return Malformed
			}
			x, _ := DecodeInterfaceDescriptor(d.Raw)
			byteIndex := x.Alternate / 8
			bit := byte(1 << (x.Alternate % 8))
			if seenAlternates[x.Number][byteIndex]&bit != 0 {
				return Malformed
			}
			seenAlternates[x.Number][byteIndex] |= bit
			if !seenNumbers[x.Number] {
				seenNumbers[x.Number] = true
				interfaces++
			}
			endpointCounts[x.Number] = 0
			current = x
			haveInterface = true
		case DescriptorEndpoint:
			if len(d.Raw) < 7 || strict && len(d.Raw) != 7 || !haveInterface {
				return Malformed
			}
			e, _ := DecodeEndpointDescriptor(d.Raw)
			if !e.Address.Valid() || e.Address.Number() == 0 {
				return Malformed
			}
			if endpointConflictBefore(
				v.descriptorBytes()[:d.Offset],
				current,
				e.Address,
			) {
				return Malformed
			}
			if endpointCounts[current.Number] == 255 {
				return Malformed
			}
			endpointCounts[current.Number]++
			if c := validateEndpoint(e, v.speed, current.Alternate); c != OK {
				return c
			}
		case DescriptorInterfaceAssociation:
			if len(d.Raw) < 8 || strict && len(d.Raw) != 8 {
				return Malformed
			}
			a, _ := DecodeInterfaceAssociationDescriptor(d.Raw)
			if a.InterfaceCount == 0 ||
				uint16(a.FirstInterface)+uint16(a.InterfaceCount) > 256 {
				return Malformed
			}
			for i := uint16(a.FirstInterface); i < uint16(a.FirstInterface)+uint16(a.InterfaceCount); i++ {
				if iadStarted[i] || seenNumbers[i] {
					return Malformed
				}
				iadStarted[i] = true
			}
		default:
			if len(d.Raw) < 2 {
				return Malformed
			}
		}
	}
	if haveInterface && endpointCounts[current.Number] != current.NumEndpoints {
		return Malformed
	}
	if interfaces != uint16(v.head.NumInterfaces) {
		return Malformed
	}
	for i := range seenNumbers {
		if seenNumbers[i] && seenAlternates[i][0]&1 == 0 {
			return Malformed
		}
	}
	// Every IAD range must consist of present contiguous interface numbers;
	// IADs associate interface numbers, not alternate-setting records.
	it = NewDescriptorIter(v.descriptorBytes())
	for {
		d, ok, c := it.Next()
		if c != OK {
			return c
		}
		if !ok {
			break
		}
		if d.Type == DescriptorInterfaceAssociation {
			a, _ := DecodeInterfaceAssociationDescriptor(d.Raw)
			for j := uint16(a.FirstInterface); j < uint16(a.FirstInterface)+uint16(a.InterfaceCount); j++ {
				if !seenNumbers[j] {
					return Malformed
				}
			}
		}
	}
	return OK
}

func validateEndpoint(e EndpointDescriptor, speed Speed, alternate uint8) Code {
	t := e.TransferType()
	if t == Interrupt || t == Isochronous {
		if _, c := PeriodicInterval(speed, t, e.Interval); c != OK {
			return c
		}
	}
	m := e.MaxPacketSize & 0x7ff
	hb := (e.MaxPacketSize >> 11) & 3
	if e.MaxPacketSize&0xe000 != 0 || hb == 3 {
		return Malformed
	}
	switch speed {
	case Low:
		if t == Isochronous || t == Bulk {
			return Unsupported
		}
		if t == Control && m != 8 {
			return Malformed
		}
		if t == Interrupt && (m == 0 || m > 8) {
			return Malformed
		}
		if t == Control || t == Interrupt {
			if e.MaxPacketSize&0x1800 != 0 {
				return Malformed
			}
		}
	case Full:
		if hb != 0 {
			return Malformed
		}
		switch t {
		case Control:
			if m != 8 && m != 16 && m != 32 && m != 64 {
				return Malformed
			}
		case Bulk:
			if m != 8 && m != 16 && m != 32 && m != 64 {
				return Malformed
			}
		case Interrupt:
			if m == 0 || m > 64 {
				return Malformed
			}
		case Isochronous:
			if (m == 0 && alternate != 0) || m > 1023 {
				return Malformed
			}
		}
	case High:
		switch t {
		case Control:
			if m != 64 || hb != 0 {
				return Malformed
			}
		case Bulk:
			if m != 512 || hb != 0 {
				return Malformed
			}
		case Interrupt, Isochronous:
			if (m == 0 && (t != Isochronous || alternate != 0)) || m > 1024 {
				return Malformed
			}
			if t == Interrupt && alternate == 0 && m > 64 {
				return Malformed
			}
			if hb > 0 && e.Interval != 1 {
				return Malformed
			}
			if hb == 1 && m < 513 {
				return Malformed
			}
			if hb == 2 && m < 683 {
				return Malformed
			}
		}
	}
	if alternate == 0 && t == Isochronous && m != 0 {
		return Malformed
	}
	// Isochronous has only sync/usage bits; interrupt/bulk/control reserved
	// bits
	// are checked separately below.
	switch t {
	case Control, Bulk:
		if e.Attributes&0xfc != 0 {
			return Malformed
		}
	case Interrupt:
		if e.Attributes&0xfc != 0 {
			return Malformed
		}
	case Isochronous:
		if e.Attributes&0xc0 != 0 {
			return Malformed
		}
	}
	return OK
}
