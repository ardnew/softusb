package class

import "github.com/ardnew/softusb/usb"

// Validate checks the borrowed report tables against their descriptor without
// allocating. Report buffers hold payload bytes, not an ID prefix.
func (h *HID) Validate() usb.Code {
	if h == nil || len(h.ReportDescriptor) > 0xffff {
		return usb.Malformed
	}
	parsed := len(h.ReportDescriptor) != 0
	var layout hidReportLayout
	if parsed {
		if code := parseHIDReportDescriptor(
			h.ReportDescriptor,
			&layout,
		); code != usb.OK {
			return code
		}
	}
	hasNumbered, hasUnnumbered := false, false
	for i := range h.Reports {
		r := h.Reports[i]
		t := reportTypeIndex(r.Type)
		if t < 0 {
			return usb.Malformed
		}
		if r.ID == 0 {
			hasUnnumbered = true
		} else {
			hasNumbered = true
		}
		for j := range i {
			if h.Reports[j].Type == r.Type && h.Reports[j].ID == r.ID {
				return usb.Malformed
			}
		}
		if parsed && (!layout.present[t][r.ID] ||
			int(layout.lengths[t][r.ID]) != len(r.Buffer)) {
			return usb.Malformed
		}
	}
	if hasNumbered && hasUnnumbered {
		return usb.Malformed
	}
	if parsed {
		for t := range layout.present {
			for id := range layout.present[t] {
				if layout.present[t][id] &&
					h.report(reportTypeForIndex(t), uint8(id)) == nil {
					return usb.Malformed
				}
			}
		}
		if h.Boot && !validBootReports(&layout) {
			return usb.Malformed
		}
	}
	for i := range h.Idle {
		id := h.Idle[i].ID
		if parsed {
			if id == 0 {
				if !hasInputReports(&layout) {
					return usb.Malformed
				}
			} else if !layout.present[0][id] {
				return usb.Malformed
			}
		} else if !h.hasReportID(id) {
			return usb.Malformed
		}
		for j := range i {
			if h.Idle[j].ID == id {
				return usb.Malformed
			}
		}
	}
	return usb.OK
}

func reportTypeIndex(t uint8) int {
	switch t {
	case HIDInputReport:
		return 0
	case HIDOutputReport:
		return 1
	case HIDFeatureReport:
		return 2
	default:
		return -1
	}
}

func reportTypeForIndex(t int) uint8 {
	switch t {
	case 0:
		return HIDInputReport
	case 1:
		return HIDOutputReport
	default:
		return HIDFeatureReport
	}
}

func hasInputReports(layout *hidReportLayout) bool {
	for id := range layout.present[0] {
		if layout.present[0][id] {
			return true
		}
	}
	return false
}

func validBootReports(layout *hidReportLayout) bool {
	var inputID uint8
	inputCount := 0
	for id := range layout.present[0] {
		if layout.present[0][id] {
			inputID = uint8(id)
			inputCount++
		}
	}
	if inputCount != 1 {
		return false
	}
	inputBytes := layout.lengths[0][inputID]
	outputCount := 0
	for id := range layout.present[1] {
		if layout.present[1][id] {
			outputCount++
			if uint8(id) != inputID || layout.lengths[1][id] != 1 {
				return false
			}
		}
	}
	if inputBytes == 8 {
		return outputCount <= 1
	}
	return inputBytes == 3 && outputCount == 0
}

func (h *HID) hasIdle(id uint8) bool {
	for i := range h.Idle {
		if h.Idle[i].ID == id {
			return true
		}
	}
	return false
}

func (h *HID) hasReportID(id uint8) bool {
	for i := range h.Reports {
		if h.Reports[i].ID == id {
			return true
		}
	}
	return false
}
