package class

import (
	"bytes"
	"time"

	"github.com/ardnew/softusb/usb"
)

// ReadInterruptIn serves one input report from a host-polled interrupt endpoint.
// A false ready result means every report is unchanged and still inside its idle
// interval.
//
// The report payload buffer in Reports stores the last transmitted payload.
// dst and consumer storage are borrowed only for this call.
func (h *HID) ReadInterruptIn(
	now time.Time,
	dst []byte,
) (n int, ready bool, code usb.Code) {
	if h == nil {
		return 0, false, usb.InvalidState
	}
	if code = h.Validate(); code != usb.OK {
		return 0, false, code
	}
	if h.GetReport == nil {
		return 0, false, usb.Unsupported
	}
	if len(h.Reports) == 0 {
		return 0, false, usb.Unsupported
	}
	start := h.inputCursor % len(h.Reports)
	for step := range len(h.Reports) {
		i := (start + step) % len(h.Reports)
		r := &h.Reports[i]
		if r.Type != HIDInputReport {
			continue
		}
		boot := h.Boot && h.Protocol() == 0
		prefix := 0
		if !boot && r.ID != 0 {
			prefix = 1
		}
		wire := len(r.Buffer) + prefix
		if len(dst) < wire {
			return 0, false, usb.ShortBuffer
		}
		payload := dst[prefix:wire]
		got, c := h.GetReport.ReadReport(HIDInputReport, r.ID, payload)
		if c != usb.OK {
			return 0, false, c
		}
		if got != len(r.Buffer) {
			return 0, false, usb.Malformed
		}
		if prefix != 0 {
			dst[0] = r.ID
		}
		h.inputCursor = (i + 1) % len(h.Reports)
		changed := !bytes.Equal(payload, r.Buffer)
		mask := uint64(1) << (r.ID % 64)
		seen := h.inputSent[r.ID/64]&mask != 0
		idle, ok := h.IdleDuration(r.ID)
		if !ok {
			return 0, false, usb.Malformed
		}
		idleDue := false
		if seen && idle != 0 && !now.Before(h.lastInput[r.ID]) {
			idleDue = now.Sub(
				h.lastInput[r.ID],
			) >= time.Duration(
				idle,
			)*4*time.Millisecond
		}
		if seen && !changed && !idleDue {
			continue
		}
		copy(r.Buffer, payload)
		h.inputSent[r.ID/64] |= mask
		h.lastInput[r.ID] = now
		return wire, true, usb.OK
	}
	return 0, false, usb.OK
}

// WriteInterruptOut accepts one exact Output report from an interrupt OUT
// endpoint. Report IDs are decoded only in report protocol; boot protocol uses
// its fixed, unprefixed boot report layout.
func (h *HID) WriteInterruptOut(packet []byte) usb.Code {
	if h == nil {
		return usb.InvalidState
	}
	if code := h.Validate(); code != usb.OK {
		return code
	}
	if h.SetReport == nil {
		return usb.Unsupported
	}
	boot := h.Boot && h.Protocol() == 0
	var r *HIDReport
	prefix := 0
	if boot {
		for i := range h.Reports {
			if h.Reports[i].Type != HIDOutputReport {
				continue
			}
			if r != nil {
				return usb.Malformed
			}
			r = &h.Reports[i]
		}
	} else {
		id := uint8(0)
		if len(packet) != 0 && h.reportIDsPresent() {
			id = packet[0]
			prefix = 1
		}
		r = h.report(HIDOutputReport, id)
	}
	if r == nil {
		return usb.Stall
	}
	if len(packet) != len(r.Buffer)+prefix {
		return usb.Malformed
	}
	payload := packet[prefix:]
	if prefix != 0 && packet[0] != r.ID {
		return usb.Malformed
	}
	if code := h.SetReport.WriteReport(
		HIDOutputReport,
		r.ID,
		payload,
	); code != usb.OK {
		return code
	}
	copy(r.Buffer, payload)
	return usb.OK
}

func (h *HID) reportIDsPresent() bool {
	for i := range h.Reports {
		if h.Reports[i].ID != 0 {
			return true
		}
	}
	return false
}

func (h *HID) hasInputReportID(id uint8) bool {
	return h.report(HIDInputReport, id) != nil
}

func (h *HID) hasAnyInputReport() bool {
	for i := range h.Reports {
		if h.Reports[i].Type == HIDInputReport {
			return true
		}
	}
	return false
}

func (h *HID) validIdleID(id uint8) bool {
	if len(h.ReportDescriptor) == 0 {
		if id == 0 {
			return h.hasAnyInputReport() || len(h.Idle) != 0
		}
		return h.hasInputReportID(id) || h.hasIdle(id)
	}
	if id == 0 {
		return h.hasAnyInputReport()
	}
	return h.hasInputReportID(id)
}

func (h *HID) setIdle(id, duration uint8) {
	if id == 0 {
		foundZero := false
		for i := range h.Idle {
			h.Idle[i].Duration = duration
			foundZero = foundZero || h.Idle[i].ID == 0
		}
		clear(h.extraIdleSet[:])
		if !foundZero && len(h.ReportDescriptor) != 0 {
			h.extraIdle[0] = duration
			h.extraIdleSet[0] = 1
		}
	} else {
		found := false
		for i := range h.Idle {
			if h.Idle[i].ID == id {
				h.Idle[i].Duration = duration
				found = true
				break
			}
		}
		if !found {
			h.extraIdle[id] = duration
			h.extraIdleSet[id/64] |= uint64(1) << (id % 64)
		}
	}
	h.resetInputSchedule()
}

func (h *HID) resetInputSchedule() {
	clear(h.inputSent[:])
	clear(h.lastInput[:])
	h.inputCursor = 0
}

func (h *HID) reportForProtocol(reportType, id uint8) *HIDReport {
	if h.Boot && h.Protocol() == 0 && id == 0 {
		var match *HIDReport
		for i := range h.Reports {
			if h.Reports[i].Type != reportType {
				continue
			}
			if match != nil {
				return nil
			}
			match = &h.Reports[i]
		}
		return match
	}
	return h.report(reportType, id)
}
