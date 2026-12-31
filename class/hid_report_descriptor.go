package class

import "github.com/ardnew/softusb/usb"

const hidDescriptorStackLimit = 32

type hidGlobals struct {
	reportSize  uint32
	reportCount uint32
	reportID    uint8
}

// hidReportLayout stores payload lengths without Report ID prefixes. The parser
// uses fixed storage so descriptor validation never allocates.
type hidReportLayout struct {
	lengths [3][256]uint16
	present [3][256]bool
	owners  [3][256]uint16
}

func parseHIDReportDescriptor(src []byte, layout *hidReportLayout) usb.Code {
	if len(src) == 0 || len(src) > 0xffff || layout == nil {
		return usb.Malformed
	}
	*layout = hidReportLayout{}
	var globals hidGlobals
	var globalStack [hidDescriptorStackLimit]hidGlobals
	var globalDepth int
	var collections [hidDescriptorStackLimit]uint8
	var collectionDepth int
	var topCollection uint16
	var topApplication bool
	hasReportID := false
	var totalBits [3][256]uint32
	pos := 0
	for pos < len(src) {
		prefix := src[pos]
		pos++
		if prefix == 0xfe {
			if len(src)-pos < 2 {
				return usb.Malformed
			}
			n := int(src[pos])
			pos += 2 // length and long-item tag
			if n > len(src)-pos {
				return usb.Malformed
			}
			pos += n
			continue
		}
		size := int(prefix & 3)
		if size == 3 {
			size = 4
		}
		if size > len(src)-pos {
			return usb.Malformed
		}
		var value uint32
		for i := range size {
			value |= uint32(src[pos+i]) << (8 * i)
		}
		pos += size
		kind, tag := (prefix>>2)&3, prefix>>4
		switch kind {
		case 0: // Main item
			switch tag {
			case 8, 9, 11: // Input, Output, Feature
				if (size != 1 && size != 2 && size != 4) ||
					collectionDepth == 0 ||
					!topApplication ||
					globals.reportSize == 0 ||
					globals.reportSize > 32 ||
					globals.reportCount == 0 {
					return usb.Malformed
				}
				t := int(tag - 8)
				if tag == 11 {
					t = 2
				}
				id := globals.reportID
				bits := uint64(globals.reportSize) * uint64(globals.reportCount)
				if bits == 0 || bits > 0xffff*8 {
					return usb.Malformed
				}
				total := uint64(totalBits[t][id]) + bits
				if total > 0xffff*8 {
					return usb.Malformed
				}
				if layout.present[t][id] &&
					layout.owners[t][id] != topCollection {
					return usb.Malformed
				}
				layout.present[t][id] = true
				layout.owners[t][id] = topCollection
				totalBits[t][id] = uint32(total)
			case 10: // Collection
				if size != 1 || value > 6 ||
					collectionDepth == hidDescriptorStackLimit {
					return usb.Malformed
				}
				if collectionDepth == 0 {
					if value != 1 { // Top-level collections are Application collections.
						return usb.Malformed
					}
					topCollection++
					topApplication = true
				}
				collections[collectionDepth] = uint8(value)
				collectionDepth++
			case 12: // End Collection
				if size != 0 || collectionDepth == 0 {
					return usb.Malformed
				}
				collectionDepth--
				if collectionDepth == 0 {
					topApplication = false
				}
			default:
				return usb.Malformed
			}
		case 1: // Global item
			switch tag {
			case 7: // Report Size
				if size == 0 || value == 0 || value > 32 {
					return usb.Malformed
				}
				globals.reportSize = value
			case 8: // Report ID
				if size != 1 || value == 0 {
					return usb.Malformed
				}
				globals.reportID = uint8(value)
				hasReportID = true
			case 9: // Report Count
				if size == 0 || value == 0 {
					return usb.Malformed
				}
				globals.reportCount = value
			case 10: // Push
				if size != 0 || globalDepth == hidDescriptorStackLimit {
					return usb.Malformed
				}
				globalStack[globalDepth] = globals
				globalDepth++
			case 11: // Pop
				if size != 0 || globalDepth == 0 {
					return usb.Malformed
				}
				globalDepth--
				globals = globalStack[globalDepth]
			}
		case 2: // Local items are scoped to the next Main item; usage semantics
			// do not change report layout, and all item byte bounds were
			// checked.
		case 3: // Reserved item type; safely ignore its bounded payload.
		}
	}
	if collectionDepth != 0 || globalDepth != 0 || topCollection == 0 {
		return usb.Malformed
	}
	seen := false
	for t := range layout.present {
		for id := range layout.present[t] {
			if !layout.present[t][id] {
				continue
			}
			if hasReportID && id == 0 {
				return usb.Malformed
			}
			length := (uint64(totalBits[t][id]) + 7) / 8
			if length == 0 || length > 0xffff {
				return usb.Malformed
			}
			layout.lengths[t][id] = uint16(length)
			seen = true
		}
	}
	if !seen {
		return usb.Malformed
	}
	return usb.OK
}
