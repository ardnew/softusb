package functionfs

import (
	"encoding/binary"
	"unicode/utf8"

	"github.com/ardnew/softusb/usb"
)

const (
	descMagicV2   = 3
	stringsMagic  = 2
	flagFullSpeed = 1
	flagHighSpeed = 2
	descConfig    = usb.DescriptorConfiguration
	descInterface = usb.DescriptorInterface
	descEndpoint  = usb.DescriptorEndpoint
	descIAD       = usb.DescriptorInterfaceAssociation
	descHID       = 0x21
	descCDCFunc   = 0x24
	classHID      = 3
	classVendor   = 0xff
)

// DescriptorSet supplies complete canonical configuration images for the
// speeds supported by one FunctionFS function. String indexes in both images
// are one-based indexes into each language's Strings slice.
type DescriptorSet struct {
	FullSpeed       []byte
	HighSpeed       []byte
	Languages       []Language
	RequiredControl usb.ControlCommit
}

// Language contains the localized strings in descriptor-index order.
type Language struct {
	ID      uint16
	Strings []string
}

// EndpointSpec records one interface's endpoint descriptors at each speed.
type EndpointSpec struct {
	Interface uint8
	FullSpeed usb.EndpointDescriptor
	HighSpeed usb.EndpointDescriptor
}

// Image owns independent FunctionFS registration streams and admitted topology.
// Treat its fields as immutable after Compile returns.
type Image struct {
	DescriptorBytes []byte
	StringBytes     []byte
	Interfaces      int
	Endpoints       []EndpointSpec
}

type topology struct {
	interfaces         int
	endpoints          []usb.EndpointDescriptor
	endpointInterfaces []uint8
	maxString          uint8
}

// Compile validates and admits the topology FunctionFS can remap, then creates
// v2 descriptor and string streams. It does not retain aliases to set's slices.
func Compile(set DescriptorSet) (*Image, usb.Code) {
	if set.RequiredControl&usb.RejectOUTBeforeStatus != 0 ||
		set.RequiredControl & ^(usb.DelayNoDataStatus|usb.RejectOUTBeforeStatus) != 0 {
		return nil, usb.Unsupported
	}
	fs, code := parseTopology(set.FullSpeed, usb.Full)
	if code != usb.OK {
		return nil, code
	}
	var hs topology
	maxString := fs.maxString
	if len(set.HighSpeed) != 0 {
		hs, code = parseTopology(set.HighSpeed, usb.High)
		if code != usb.OK {
			return nil, code
		}
		if !sameTopology(fs, hs) {
			return nil, usb.Malformed
		}
		if hs.maxString > maxString {
			maxString = hs.maxString
		}
	}
	if code = validateStrings(set.Languages, maxString); code != usb.OK {
		return nil, code
	}

	fsCount, code := descriptorCount(set.FullSpeed)
	if code != usb.OK {
		return nil, code
	}
	hsCount := 0
	if len(set.HighSpeed) != 0 {
		hsCount, code = descriptorCount(set.HighSpeed)
		if code != usb.OK {
			return nil, code
		}
	}
	descBytes := 12 + 4
	if hsCount != 0 {
		descBytes += 4
	}
	descBytes += len(set.FullSpeed) - 9
	if hsCount != 0 {
		descBytes += len(set.HighSpeed) - 9
	}
	out := &Image{
		DescriptorBytes: make([]byte, descBytes),
		StringBytes:     encodeStrings(set.Languages),
		Interfaces:      fs.interfaces,
	}
	binary.LittleEndian.PutUint32(out.DescriptorBytes[0:4], descMagicV2)
	binary.LittleEndian.PutUint32(out.DescriptorBytes[4:8], uint32(descBytes))
	flags := uint32(flagFullSpeed)
	if hsCount != 0 {
		flags |= flagHighSpeed
	}
	binary.LittleEndian.PutUint32(out.DescriptorBytes[8:12], flags)
	pos := 12
	binary.LittleEndian.PutUint32(
		out.DescriptorBytes[pos:pos+4],
		uint32(fsCount),
	)
	pos += 4
	if hsCount != 0 {
		binary.LittleEndian.PutUint32(
			out.DescriptorBytes[pos:pos+4],
			uint32(hsCount),
		)
		pos += 4
	}
	copy(out.DescriptorBytes[pos:], set.FullSpeed[9:])
	pos += len(set.FullSpeed) - 9
	if hsCount != 0 {
		copy(out.DescriptorBytes[pos:], set.HighSpeed[9:])
	}
	out.Endpoints = make([]EndpointSpec, len(fs.endpoints))
	for i, ep := range fs.endpoints {
		out.Endpoints[i] = EndpointSpec{
			Interface: fs.endpointInterfaces[i],
			FullSpeed: ep,
		}
		if hsCount != 0 {
			out.Endpoints[i].HighSpeed = hs.endpoints[i]
		}
	}
	return out, usb.OK
}

func descriptorCount(config []byte) (int, usb.Code) {
	it := usb.NewDescriptorIter(config[9:])
	n := 0
	for {
		_, ok, c := it.Next()
		if c != usb.OK {
			return 0, c
		}
		if !ok {
			break
		}
		n++
	}
	return n, usb.OK
}

func parseTopology(config []byte, speed usb.Speed) (topology, usb.Code) {
	if c := usb.ValidateGeneratedConfig(config, speed); c != usb.OK {
		return topology{}, c
	}
	view, c := usb.ParseConfig(config, speed)
	if c != usb.OK {
		return topology{}, c
	}
	var result topology
	var iface usb.InterfaceDescriptor
	haveIface, hidSeen := false, false
	var endpointCount uint8
	finishInterface := func() usb.Code {
		if !haveIface {
			return usb.OK
		}
		if endpointCount != iface.NumEndpoints {
			return usb.ShortBuffer
		}
		if (iface.Class == classHID) != hidSeen {
			return usb.Malformed
		}
		return usb.OK
	}
	it := usb.NewDescriptorIter(view.Raw()[9:])
	for {
		d, ok, code := it.Next()
		if code != usb.OK {
			return topology{}, code
		}
		if !ok {
			break
		}
		switch d.Type {
		case descInterface:
			if code := finishInterface(); code != usb.OK {
				return topology{}, code
			}
			iface, c = usb.DecodeInterfaceDescriptor(d.Raw)
			if c != usb.OK {
				return topology{}, c
			}
			if iface.Number != uint8(result.interfaces) ||
				iface.Alternate != 0 {
				return topology{}, usb.Unsupported
			}
			if iface.Class != classVendor && iface.Class != classHID {
				return topology{}, usb.Unsupported
			}
			result.interfaces++
			if iface.StringIndex > result.maxString {
				result.maxString = iface.StringIndex
			}
			haveIface, hidSeen, endpointCount = true, false, 0
		case descEndpoint:
			if !haveIface {
				return topology{}, usb.Malformed
			}
			ep, code := usb.DecodeEndpointDescriptor(d.Raw)
			if code != usb.OK {
				return topology{}, code
			}
			if ep.TransferType() != usb.Bulk &&
				ep.TransferType() != usb.Interrupt {
				return topology{}, usb.Unsupported
			}
			endpointCount++
			result.endpoints = append(result.endpoints, ep)
			result.endpointInterfaces = append(
				result.endpointInterfaces,
				iface.Number,
			)
		case descHID:
			if !haveIface || iface.Class != classHID || hidSeen ||
				len(d.Raw) != 9 {
				return topology{}, usb.Unsupported
			}
			hidSeen = true
		case descConfig:
			return topology{}, usb.Malformed
		case descIAD, descCDCFunc:
			// Linux v6.12 ffs_do_single_desc rejects CDC functional
			// descriptors;
			// IAD bFirstInterface is not an interface relocation entity either.
			return topology{}, usb.Unsupported
		default:
			return topology{}, usb.Unsupported
		}
	}
	if c := finishInterface(); c != usb.OK {
		return topology{}, c
	}
	if result.interfaces == 0 || result.interfaces != int(view.Interfaces()) {
		return topology{}, usb.Malformed
	}
	if len(result.endpoints) > 30 {
		return topology{}, usb.Unsupported
	}
	return result, usb.OK
}

func sameTopology(a, b topology) bool {
	if a.interfaces != b.interfaces || len(a.endpoints) != len(b.endpoints) ||
		len(a.endpointInterfaces) != len(b.endpointInterfaces) {
		return false
	}
	for i := range a.endpoints {
		x, y := a.endpoints[i], b.endpoints[i]
		if a.endpointInterfaces[i] != b.endpointInterfaces[i] ||
			x.Address != y.Address ||
			x.TransferType() != y.TransferType() {
			return false
		}
	}
	return true
}

func validateStrings(langs []Language, maxRef uint8) usb.Code {
	if len(langs) == 0 {
		if maxRef != 0 {
			return usb.Malformed
		}
		return usb.OK
	}
	if maxRef == 0 {
		return usb.Malformed
	}
	total := uint64(16)
	if uint64(len(langs)) > uint64(^uint32(0)) {
		return usb.Malformed
	}
	seen := make(map[uint16]struct{}, len(langs))
	for _, lang := range langs {
		if lang.ID == 0 || len(lang.Strings) != int(maxRef) {
			return usb.Malformed
		}
		if _, ok := seen[lang.ID]; ok {
			return usb.Malformed
		}
		seen[lang.ID] = struct{}{}
		total += 2
		for _, s := range lang.Strings {
			if !validFunctionString(s) {
				return usb.Malformed
			}
			total += uint64(len(s)) + 1
			if total > uint64(^uint32(0)) || total > uint64(^uint(0)>>1) {
				return usb.Malformed
			}
		}
	}
	return usb.OK
}

func validFunctionString(s string) bool {
	units := 0
	for len(s) != 0 {
		r, n := utf8.DecodeRuneInString(s)
		if r == 0 || r == utf8.RuneError && n == 1 {
			return false
		}
		units++
		if r > 0xffff {
			units++
		}
		// The USB descriptor length permits at most 126 UTF-16 code units.
		if units > 126 {
			return false
		}
		s = s[n:]
	}
	return true
}

func encodeStrings(langs []Language) []byte {
	count := 0
	if len(langs) != 0 {
		count = len(langs[0].Strings)
	}
	n := 16
	for _, l := range langs {
		for _, s := range l.Strings {
			n += 2 + len(s) + 1
		}
	}
	out := make([]byte, n)
	binary.LittleEndian.PutUint32(out[0:4], stringsMagic)
	binary.LittleEndian.PutUint32(out[4:8], uint32(n))
	binary.LittleEndian.PutUint32(out[8:12], uint32(count))
	binary.LittleEndian.PutUint32(out[12:16], uint32(len(langs)))
	pos := 16
	for _, l := range langs {
		binary.LittleEndian.PutUint16(out[pos:pos+2], l.ID)
		pos += 2
		for _, s := range l.Strings {
			copy(out[pos:], s)
			pos += len(s)
			out[pos] = 0
			pos++
		}
	}
	return out
}
