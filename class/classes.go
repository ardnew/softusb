// Package class implements caller-configured USB function-class control
// handlers.
package class

import (
	"time"

	"github.com/ardnew/softusb/device"
	"github.com/ardnew/softusb/usb"
)

const (
	classRequestType         = 0x20
	interfaceRecipient       = 0x01
	HIDInputReport     uint8 = 1
	HIDOutputReport    uint8 = 2
	HIDFeatureReport   uint8 = 3
)

type HIDReport struct {
	Type, ID uint8
	Buffer   []byte
}
type HIDIdle struct{ ID, Duration uint8 }

// ReportReader fills the report payload, excluding its Report ID prefix, in dst
// and returns the exact length.
// dst is borrowed for the call and must not be retained.
type ReportReader interface {
	ReadReport(reportType, id uint8, dst []byte) (int, usb.Code)
}
type ReportWriter interface {
	WriteReport(reportType, id uint8, payload []byte) usb.Code
}

// HID serves one HID interface. Descriptor, report buffers and idle entries
// are borrowed caller storage. Protocol and idle accessors expose live state.
type HID struct {
	Interface           uint8
	HIDClassDescriptor  []byte // caller-owned HID class descriptor
	ReportDescriptor    []byte
	Reports             []HIDReport // Buffer stores payload without a Report ID prefix
	Idle                []HIDIdle
	Boot                bool
	GetReport           ReportReader
	SetReport           ReportWriter
	protocol            uint8
	protocolInitialized bool
	inputCursor         int
	inputSent           [4]uint64
	lastInput           [256]time.Time
	extraIdle           [256]uint8
	extraIdleSet        [4]uint64
}

func (h *HID) InterfaceNumber() uint8 { return h.Interface }
func (h *HID) Protocol() uint8 {
	if h == nil {
		return 0
	}
	if !h.protocolInitialized {
		return 1
	}
	return h.protocol
}

func (h *HID) IdleDuration(id uint8) (uint8, bool) {
	if h == nil {
		return 0, false
	}
	if len(h.ReportDescriptor) == 0 {
		for i := range h.Idle {
			if h.Idle[i].ID == id {
				return h.Idle[i].Duration, true
			}
		}
		return 0, false
	}
	if id == 0 {
		if !h.hasAnyInputReport() {
			return 0, false
		}
	} else if !h.hasInputReportID(id) {
		return 0, false
	}
	for i := range h.Idle {
		if h.Idle[i].ID == id {
			return h.Idle[i].Duration, true
		}
	}
	if h.extraIdleSet[id/64]&(uint64(1)<<(id%64)) != 0 {
		return h.extraIdle[id], true
	}
	if id != 0 {
		for i := range h.Idle {
			if h.Idle[i].ID == 0 {
				return h.Idle[i].Duration, true
			}
		}
		if h.extraIdleSet[0]&1 != 0 {
			return h.extraIdle[0], true
		}
	}
	return 0, true
}

func (h *HID) Control(s usb.Setup, scratch []byte) (device.Reply, usb.Code) {
	if h == nil {
		return device.Reply{}, usb.Unsupported
	}
	if s.Request == 6 && s.RequestType == 0x81 &&
		s.Index == uint16(h.Interface) {
		switch s.Value {
		case 0x2100:
			d := h.HIDClassDescriptor
			if len(d) != 9 || d[0] != 9 || len(h.ReportDescriptor) == 0 ||
				len(h.ReportDescriptor) > 0xffff ||
				d[1] != 0x21 ||
				d[5] != 1 ||
				d[6] != 0x22 ||
				(uint16(d[7])|uint16(d[8])<<8) != uint16(
					len(h.ReportDescriptor),
				) {
				return device.Reply{}, usb.Malformed
			}
			n := min(int(s.Length), int(d[0]))
			return device.Reply{Kind: device.DataIN, Data: d[:n]}, usb.OK
		case 0x2200:
			if len(h.ReportDescriptor) == 0 ||
				len(h.ReportDescriptor) > 0xffff {
				return device.Reply{}, usb.Stall
			}
			n := min(int(s.Length), len(h.ReportDescriptor))
			return device.Reply{
				Kind: device.DataIN,
				Data: h.ReportDescriptor[:n],
			}, usb.OK
		}
	}
	if s.RequestType&0x60 != classRequestType ||
		s.RequestType&0x1f != interfaceRecipient ||
		s.Index != uint16(h.Interface) {
		return device.Reply{}, usb.Stall
	}
	if code := h.Validate(); code != usb.OK {
		return device.Reply{}, code
	}
	switch s.Request {
	case 1:
		t, id := uint8(s.Value>>8), uint8(s.Value)
		r := h.reportForProtocol(t, id)
		if s.RequestType != 0xa1 || s.Length == 0 || r == nil {
			return device.Reply{}, usb.Stall
		}
		if h.GetReport == nil {
			return device.Reply{}, usb.Unsupported
		}
		prefix := 0
		if (!h.Boot || h.Protocol() != 0) && r.ID != 0 {
			prefix = 1
		}
		wire := len(r.Buffer) + prefix
		if wire > int(s.Length) {
			return device.Reply{}, usb.Stall
		}
		if wire > len(scratch) {
			return device.Reply{}, usb.ShortBuffer
		}
		payload := scratch[prefix:wire]
		got, code := h.GetReport.ReadReport(t, r.ID, payload)
		if code != usb.OK {
			return device.Reply{}, code
		}
		if got != len(r.Buffer) {
			return device.Reply{}, usb.Malformed
		}
		if prefix != 0 {
			scratch[0] = r.ID
		}
		return device.Reply{Kind: device.DataIN, Data: scratch[:wire]}, usb.OK
	case 2:
		id := uint8(s.Value)
		if s.RequestType != 0xa1 || s.Value>>8 != 0 || s.Length != 1 {
			return device.Reply{}, usb.Stall
		}
		v, ok := h.IdleDuration(id)
		if !ok {
			return device.Reply{}, usb.Stall
		}
		if len(scratch) < 1 {
			return device.Reply{}, usb.ShortBuffer
		}
		scratch[0] = v
		return device.Reply{Kind: device.DataIN, Data: scratch[:1]}, usb.OK
	case 3:
		if !h.Boot {
			return device.Reply{}, usb.Unsupported
		}
		if s.RequestType != 0xa1 || s.Value != 0 || s.Length != 1 {
			return device.Reply{}, usb.Stall
		}
		if len(scratch) < 1 {
			return device.Reply{}, usb.ShortBuffer
		}
		scratch[0] = h.Protocol()
		return device.Reply{Kind: device.DataIN, Data: scratch[:1]}, usb.OK
	case 9:
		t, id := uint8(s.Value>>8), uint8(s.Value)
		r := h.reportForProtocol(t, id)
		if s.RequestType != 0x21 || r == nil {
			return device.Reply{}, usb.Stall
		}
		prefix := 0
		if (!h.Boot || h.Protocol() != 0) && r.ID != 0 {
			prefix = 1
		}
		if int(s.Length) != len(r.Buffer)+prefix {
			return device.Reply{}, usb.Stall
		}
		if h.SetReport == nil {
			return device.Reply{}, usb.Unsupported
		}
		return device.Reply{Kind: device.DataOUT}, usb.OK
	case 10:
		id := uint8(s.Value)
		if s.RequestType&0x7f != 0x21 || s.Length != 0 || !h.validIdleID(id) {
			return device.Reply{}, usb.Stall
		}
		h.setIdle(id, uint8(s.Value>>8))
		return device.Reply{Kind: device.NoData}, usb.OK
	case 11:
		if !h.Boot {
			return device.Reply{}, usb.Unsupported
		}
		if s.RequestType&0x7f != 0x21 || s.Value > 1 || s.Length != 0 {
			return device.Reply{}, usb.Stall
		}
		h.protocol = uint8(s.Value)
		h.protocolInitialized = true
		h.resetInputSchedule()
		return device.Reply{Kind: device.NoData}, usb.OK
	}
	return device.Reply{}, usb.Stall
}

func (h *HID) ControlOUT(s usb.Setup, data []byte) usb.Code {
	if h == nil || s.Request != 9 || s.RequestType != 0x21 ||
		s.Index != uint16(h.Interface) ||
		len(data) != int(s.Length) {
		return usb.Stall
	}
	if code := h.Validate(); code != usb.OK {
		return code
	}
	r := h.reportForProtocol(uint8(s.Value>>8), uint8(s.Value))
	if r == nil {
		return usb.Stall
	}
	prefix := 0
	if (!h.Boot || h.Protocol() != 0) && r.ID != 0 {
		prefix = 1
	}
	if len(data) != len(r.Buffer)+prefix {
		return usb.Malformed
	}
	payload := data[prefix:]
	if prefix != 0 && data[0] != r.ID {
		return usb.Malformed
	}
	if h.SetReport == nil {
		return usb.Unsupported
	}
	if code := h.SetReport.WriteReport(r.Type, r.ID, payload); code != usb.OK {
		return code
	}
	copy(r.Buffer, payload)
	return usb.OK
}

func (h *HID) BusReset() usb.Code {
	if h == nil {
		return usb.OK
	}
	h.protocol = 1
	h.protocolInitialized = true
	for i := range h.Idle {
		h.Idle[i].Duration = 0
	}
	return usb.OK
}

func (h *HID) report(t, id uint8) *HIDReport {
	for i := range h.Reports {
		if h.Reports[i].Type == t && h.Reports[i].ID == id {
			return &h.Reports[i]
		}
	}
	return nil
}

// CDCLineCoding follows USB CDC PSTN's seven-byte, little-endian format.
type CDCLineCoding struct {
	Rate                       uint32
	StopBits, Parity, DataBits uint8
}
type (
	LineCodingConsumer  interface{ SetLineCoding(CDCLineCoding) usb.Code }
	ControlLineConsumer interface{ SetControlLineState(dtr, rts bool) usb.Code }
	BreakConsumer       interface {
		SendBreak(duration uint16) usb.Code
	}
)

// CDCACM serves requests addressed to the explicitly allocated control
// interface.
type CDCACM struct {
	ControlInterface    uint8
	LineCoding          CDCLineCoding
	SetLineCoding       LineCodingConsumer
	SetControlLineState ControlLineConsumer
	SendBreak           BreakConsumer
	serialState         uint16
	notificationPending bool
}

func (c *CDCACM) InterfaceNumber() uint8 { return c.ControlInterface }
func (c *CDCACM) Control(s usb.Setup, scratch []byte) (device.Reply, usb.Code) {
	if c == nil || s.RequestType&0x60 != classRequestType ||
		s.RequestType&0x1f != interfaceRecipient ||
		s.Index != uint16(c.ControlInterface) {
		return device.Reply{}, usb.Stall
	}
	switch s.Request {
	case 0x20: // SET_LINE_CODING
		if s.RequestType != 0x21 || s.Value != 0 || s.Length != 7 {
			return device.Reply{}, usb.Stall
		}
		if c.SetLineCoding == nil {
			return device.Reply{}, usb.Unsupported
		}
		return device.Reply{Kind: device.DataOUT}, usb.OK
	case 0x21: // GET_LINE_CODING
		if s.RequestType != 0xa1 || s.Value != 0 || s.Length != 7 {
			return device.Reply{}, usb.Stall
		}
		if !validLineCoding(c.LineCoding) {
			return device.Reply{}, usb.Malformed
		}
		if len(scratch) < 7 {
			return device.Reply{}, usb.ShortBuffer
		}
		putLineCoding(scratch, c.LineCoding)
		return device.Reply{Kind: device.DataIN, Data: scratch[:7]}, usb.OK
	case 0x22:
		if s.RequestType&0x7f != 0x21 || s.Length != 0 ||
			s.Value&^uint16(3) != 0 {
			return device.Reply{}, usb.Stall
		}
		if c.SetControlLineState == nil {
			return device.Reply{}, usb.Unsupported
		}
		if code := c.SetControlLineState.SetControlLineState(
			s.Value&1 != 0,
			s.Value&2 != 0,
		); code != usb.OK {
			return device.Reply{}, code
		}
		return device.Reply{Kind: device.NoData}, usb.OK
	case 0x23:
		if s.RequestType&0x7f != 0x21 || s.Length != 0 {
			return device.Reply{}, usb.Stall
		}
		if c.SendBreak == nil {
			return device.Reply{}, usb.Unsupported
		}
		if code := c.SendBreak.SendBreak(s.Value); code != usb.OK {
			return device.Reply{}, code
		}
		return device.Reply{Kind: device.NoData}, usb.OK
	}
	return device.Reply{}, usb.Stall
}

func (c *CDCACM) ControlOUT(s usb.Setup, data []byte) usb.Code {
	if c == nil || s.Request != 0x20 || s.RequestType != 0x21 ||
		s.Index != uint16(c.ControlInterface) ||
		s.Value != 0 ||
		s.Length != 7 ||
		len(data) != 7 {
		return usb.Stall
	}
	v := CDCLineCoding{
		Rate: uint32(
			data[0],
		) | uint32(
			data[1],
		)<<8 | uint32(
			data[2],
		)<<16 | uint32(
			data[3],
		)<<24,
		StopBits: data[4],
		Parity:   data[5],
		DataBits: data[6],
	}
	if !validLineCoding(v) {
		return usb.Malformed
	}
	if c.SetLineCoding == nil {
		return usb.Unsupported
	}
	if code := c.SetLineCoding.SetLineCoding(v); code != usb.OK {
		return code
	}
	c.LineCoding = v
	return usb.OK
}

func (c *CDCACM) BusReset() usb.Code {
	if c == nil {
		return usb.InvalidState
	}
	c.serialState = 0
	c.notificationPending = false
	if c.SetControlLineState != nil {
		return c.SetControlLineState.SetControlLineState(false, false)
	}
	return usb.OK
}

func putLineCoding(d []byte, v CDCLineCoding) {
	d[0] = byte(v.Rate)
	d[1] = byte(v.Rate >> 8)
	d[2] = byte(v.Rate >> 16)
	d[3] = byte(v.Rate >> 24)
	d[4] = v.StopBits
	d[5] = v.Parity
	d[6] = v.DataBits
}

func validLineCoding(v CDCLineCoding) bool {
	if v.StopBits > 2 || v.Parity > 4 {
		return false
	}
	switch v.DataBits {
	case 5, 6, 7, 8, 16:
		return true
	}
	return false
}

// BOTTransport distinguishes BOT class Reset (preserving HALT/toggles) from
// notification of a real bus reset after native endpoint retirement/reset.
type (
	BOTTransport interface {
		ResetTransport() usb.Code
		BusReset() usb.Code
	}
	BOT struct {
		Interface      uint8
		MaxLUN         uint8
		ResetTransport BOTTransport
	}
)

func (b *BOT) InterfaceNumber() uint8 { return b.Interface }
func (b *BOT) Control(s usb.Setup, scratch []byte) (device.Reply, usb.Code) {
	if b == nil || s.RequestType&0x60 != classRequestType ||
		s.RequestType&0x1f != interfaceRecipient ||
		s.Index != uint16(b.Interface) {
		return device.Reply{}, usb.Stall
	}
	switch s.Request {
	case 0xfe:
		if s.RequestType != 0xa1 || s.Value != 0 || s.Length != 1 {
			return device.Reply{}, usb.Stall
		}
		if len(scratch) < 1 {
			return device.Reply{}, usb.ShortBuffer
		}
		if b.MaxLUN > 15 {
			return device.Reply{}, usb.Malformed
		}
		scratch[0] = b.MaxLUN
		return device.Reply{Kind: device.DataIN, Data: scratch[:1]}, usb.OK
	case 0xff:
		if s.RequestType&0x7f != 0x21 || s.Value != 0 || s.Length != 0 {
			return device.Reply{}, usb.Stall
		}
		if b.ResetTransport == nil {
			return device.Reply{}, usb.Unsupported
		}
		if code := b.ResetTransport.ResetTransport(); code != usb.OK {
			return device.Reply{}, code
		}
		return device.Reply{Kind: device.NoData}, usb.OK
	}
	return device.Reply{}, usb.Stall
}

func (b *BOT) ControlOUT(s usb.Setup, data []byte) usb.Code {
	if b == nil || s.Request != 0xff || s.RequestType&0x7f != 0x21 ||
		s.Value != 0 ||
		s.Index != uint16(b.Interface) ||
		s.Length != 0 ||
		len(data) != 0 {
		return usb.Stall
	}
	return usb.OK
}

func (b *BOT) BusReset() usb.Code {
	if b == nil || b.ResetTransport == nil {
		return usb.Unsupported
	}
	return b.ResetTransport.BusReset()
}

// Binding names an interface explicitly; its number need not equal its slot.
type Binding struct {
	Interface uint8
	Handler   device.Handler
}

// Router borrows Bindings and routes by wIndex's low byte without allocation.
type Router struct{ Bindings []Binding }

func (r *Router) find(n uint8) device.Handler {
	if r == nil {
		return nil
	}
	for i := range r.Bindings {
		if r.Bindings[i].Interface == n {
			return r.Bindings[i].Handler
		}
	}
	return nil
}

func (r *Router) Control(s usb.Setup, scratch []byte) (device.Reply, usb.Code) {
	if s.Index>>8 != 0 {
		return device.Reply{}, usb.Stall
	}
	h := r.find(uint8(s.Index))
	if h == nil {
		return device.Reply{}, usb.Stall
	}
	return h.Control(s, scratch)
}

func (r *Router) ControlOUT(s usb.Setup, data []byte) usb.Code {
	if s.Index>>8 != 0 {
		return usb.Stall
	}
	h := r.find(uint8(s.Index))
	if h == nil {
		return usb.Stall
	}
	return h.ControlOUT(s, data)
}

func (r *Router) BusReset() usb.Code {
	if r == nil {
		return usb.OK
	}
	firstError := usb.OK
	for i := range r.Bindings {
		if h := r.Bindings[i].Handler; h != nil {
			if code := h.BusReset(); code != usb.OK && firstError == usb.OK {
				firstError = code
			}
		}
	}
	return firstError
}
