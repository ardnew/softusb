package usb

// LocalizedString is an explicit (index, LANGID) string descriptor mapping.
// Index zero belongs to Image.Languages, not this collection.
type LocalizedString struct {
	Index    uint8
	Language uint16
	Data     []byte
}

// Image is a caller-owned, immutable descriptor collection for one bus speed.
// Slice order supplies configuration indexes; wire Value supplies selections.
// Qualifier/OtherSpeed describe the opposite Full/High speed when supported.
// No class-specific descriptor meaning is inferred by the generic validator.
type Image struct {
	Speed          Speed
	Device         []byte
	Configurations [][]byte
	Qualifier      []byte
	OtherSpeed     [][]byte
	BOS            []byte
	Languages      []byte
	Strings        []LocalizedString
}

func (i Image) opposite() Speed {
	if i.Speed == High {
		return Full
	}
	if i.Speed == Full {
		return High
	}
	return 0
}

func (i Image) Configuration(index uint8, otherSpeed bool) (ConfigView, Code) {
	data, speed := i.Configurations, i.Speed
	if otherSpeed {
		data, speed = i.OtherSpeed, i.opposite()
	}
	if int(index) >= len(data) {
		return ConfigView{}, Unsupported
	}
	return ParseConfig(data[index], speed)
}

// String returns borrowed storage. Descriptor zero ignores LANGID as specified.
func (i Image) String(index uint8, language uint16) ([]byte, Code) {
	if index == 0 {
		if len(i.Languages) == 0 {
			return nil, Unsupported
		}
		return i.Languages, OK
	}
	for _, s := range i.Strings {
		if s.Index == index && s.Language == language {
			return s.Data, OK
		}
	}
	return nil, Unsupported
}

func (i Image) Validate() Code {
	d, c := DecodeDeviceDescriptor(i.Device)
	if c != OK {
		return c
	}
	if len(i.Device) != 18 {
		return Malformed
	}
	if c = ValidateDeviceDescriptor(d, i.Speed); c != OK {
		return c
	}
	if len(i.Configurations) != int(d.NumConfigurations) {
		return Malformed
	}
	if i.Speed == High && len(i.Qualifier) == 0 {
		return Malformed
	}
	if len(i.Qualifier) != 0 {
		if i.opposite() == 0 || d.USB < 0x0200 || len(i.Qualifier) != 10 {
			return Malformed
		}
		q, c := DecodeDeviceQualifierDescriptor(i.Qualifier)
		if c != OK {
			return c
		}
		opposite := DeviceDescriptor{
			USB:               q.USB,
			MaxPacketSize0:    q.MaxPacketSize0,
			NumConfigurations: q.NumConfigurations,
		}
		if c = ValidateDeviceDescriptor(opposite, i.opposite()); c != OK {
			return c
		}
		if len(i.OtherSpeed) != int(q.NumConfigurations) {
			return Malformed
		}
	} else if len(i.OtherSpeed) != 0 {
		return Malformed
	}
	if len(i.BOS) != 0 {
		if d.USB < 0x0201 {
			return Malformed
		}
		if c = ValidateBOS(i.BOS); c != OK {
			return c
		}
	}
	var ids [126]uint16
	count := 0
	if len(i.Languages) != 0 {
		count, c = DecodeLANGIDs(i.Languages, ids[:])
		if c != OK {
			return c
		}
		if count == 0 {
			return Malformed
		}
		for n, id := range ids[:count] {
			if id == 0 {
				return Malformed
			}
			for _, previous := range ids[:n] {
				if previous == id {
					return Malformed
				}
			}
		}
	}

	for n, s := range i.Strings {
		if s.Index == 0 {
			return Malformed
		}
		found := false
		for _, id := range ids[:count] {
			if id == s.Language {
				found = true
				break
			}
		}
		if !found {
			return Malformed
		}
		if _, c = stringScalarCount(s.Data); c != OK {
			return c
		}
		for _, previous := range i.Strings[:n] {
			if previous.Index == s.Index && previous.Language == s.Language {
				return Malformed
			}
		}
	}
	var referenced [256]bool
	referenced[d.Manufacturer], referenced[d.Product], referenced[d.SerialNumber] = true, true, true
	for set := range 2 {
		configs, speed := i.Configurations, i.Speed
		descriptorType := DescriptorConfiguration
		if set == 1 {
			configs, speed = i.OtherSpeed, i.opposite()
			descriptorType = DescriptorOtherSpeedConfiguration
		}
		var values [256]bool
		for _, data := range configs {
			if len(data) < 2 || data[1] != descriptorType {
				return Malformed
			}
			if c = ValidateGeneratedConfig(data, speed); c != OK {
				return c
			}
			v, c := ParseConfig(data, speed)
			if c != OK {
				return c
			}
			if values[v.Value()] {
				return Malformed
			}
			values[v.Value()] = true
			referenced[v.Descriptor().StringIndex] = true
			it := NewDescriptorIter(v.Raw())
			for {
				raw, ok, c := it.Next()
				if c != OK {
					return c
				}
				if !ok {
					break
				}
				switch raw.Type {
				case DescriptorInterface:
					referenced[raw.Raw[8]] = true
				case DescriptorInterfaceAssociation:
					referenced[raw.Raw[7]] = true
				}
			}
		}
	}
	for index, used := range referenced {
		if index == 0 || !used {
			continue
		}
		if count == 0 {
			return Malformed
		}
		for _, lang := range ids[:count] {
			if _, c = i.String(uint8(index), lang); c != OK {
				return Malformed
			}
		}
	}
	return OK
}
