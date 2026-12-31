package sim

import (
	"github.com/ardnew/softusb/class"
	"github.com/ardnew/softusb/device"
	"github.com/ardnew/softusb/usb"
)

// ControlHarness owns controller, application and peer storage. The peer checks
// on-wire packet PIDs independently of Engine, and consumes real class replies.
// It must not be copied after initialization. This proves portable behavior,
// never electrical signaling, ISR latency or physical USB compatibility.
type ControlHarness struct {
	Images                         ControlImages
	Engine                         device.Engine
	Native                         ControlHardware
	Peer                           ControlPeer
	HID                            class.HID
	CDC                            class.CDCACM
	MSC                            class.BOT
	Router                         class.Router
	botTransport                   controlBOTTransport
	reports                        [2]class.HIDReport
	idle                           [1]class.HIDIdle
	bindings                       [3]class.Binding
	interfaces, proposedInterfaces [4]device.InterfaceSetting
	endpoints, proposedEndpoints   [7]device.Endpoint
	receive, out, reply            [256]byte
	inputReport                    [8]byte
	outputReport                   [1]byte
	vendorReply                    [64]byte
	vendorOUT                      [65]byte
	LED                            uint8
	Coding                         class.CDCLineCoding
	DTR, RTS                       bool
	Break                          uint16
	BOTQueued                      bool
	BOTTag, BOTResidue             uint32
	BOTResets                      uint32
	RejectReport, RejectCoding     bool
	VendorChecksum                 uint32
	checks                         uint32
	Stage                          string
}

func (h *ControlHarness) check(ok bool) bool { h.checks++; return ok }
func (h *ControlHarness) initialize() usb.Code {
	h.Coding = class.CDCLineCoding{Rate: 115200, DataBits: 8}
	h.CDC = class.CDCACM{
		ControlInterface:    1,
		LineCoding:          h.Coding,
		SetLineCoding:       h,
		SetControlLineState: h,
		SendBreak:           h,
	}
	if c := h.Images.Init(); c != usb.OK {
		return c
	}
	h.reports = [2]class.HIDReport{
		{Type: class.HIDInputReport, Buffer: h.inputReport[:]},
		{Type: class.HIDOutputReport, Buffer: h.outputReport[:]},
	}
	h.idle = [1]class.HIDIdle{{ID: 0}}
	h.HID = class.HID{
		Interface:          0,
		Boot:               true,
		HIDClassDescriptor: h.Images.Full.Configurations[0][18:27],
		ReportDescriptor:   KeyboardDescriptor,
		Reports:            h.reports[:],
		Idle:               h.idle[:],
		GetReport:          h,
		SetReport:          h,
	}
	h.botTransport.h = h
	h.MSC = class.BOT{Interface: 3, MaxLUN: 1, ResetTransport: &h.botTransport}
	h.bindings = [3]class.Binding{
		{Interface: 0, Handler: &h.HID},
		{Interface: 1, Handler: &h.CDC},
		{Interface: 3, Handler: &h.MSC},
	}
	h.Router = class.Router{Bindings: h.bindings[:]}
	h.Native.TestModes = 0x3e
	if c := h.Engine.Init(
		h.Images.Full,
		h,
		&h.Native,
		device.Storage{
			OUT:                h.out[:],
			Reply:              h.reply[:],
			Interfaces:         h.interfaces[:],
			ProposedInterfaces: h.proposedInterfaces[:],
			Endpoints:          h.endpoints[:],
			ProposedEndpoints:  h.proposedEndpoints[:],
		},
	); c != usb.OK {
		return c
	}
	h.Peer = ControlPeer{Engine: &h.Engine, Hardware: &h.Native, Delay: 10}
	for n := range h.vendorReply {
		h.vendorReply[n] = byte(n)
	}
	for n := range h.vendorOUT {
		h.vendorOUT[n] = byte(n)
	}
	return h.Engine.Reset(h.Images.Full, 0)
}

func (h *ControlHarness) Control(
	s usb.Setup,
	scratch []byte,
) (device.Reply, usb.Code) {
	if s.RequestType == 0xc0 && s.Request == 0x55 && s.Value == 0 &&
		s.Index == 0 {
		return device.Reply{Kind: device.DataIN, Data: h.vendorReply[:]}, usb.OK
	}
	if s.RequestType == 0x40 && s.Request == 0x56 && s.Value == 0 &&
		s.Index == 0 &&
		s.Length == 65 {
		return device.Reply{Kind: device.DataOUT}, usb.OK
	}
	return h.Router.Control(s, scratch)
}

func (h *ControlHarness) ControlOUT(s usb.Setup, data []byte) usb.Code {
	if s.RequestType == 0x40 && s.Request == 0x56 && s.Value == 0 &&
		s.Index == 0 &&
		s.Length == 65 {
		if len(data) != 65 {
			return usb.Malformed
		}
		var sum uint32
		for n, value := range data {
			if value != byte(n) {
				return usb.Malformed
			}
			sum += uint32(value)
		}
		h.VendorChecksum = sum
		return usb.OK
	}
	return h.Router.ControlOUT(s, data)
}
func (h *ControlHarness) BusReset() usb.Code { return h.Router.BusReset() }

func (h *ControlHarness) ReadReport(
	reportType, id uint8,
	dst []byte,
) (int, usb.Code) {
	if id != 0 {
		return 0, usb.Unsupported
	}
	switch reportType {
	case class.HIDInputReport:
		if len(dst) < len(h.inputReport) {
			return 0, usb.ShortBuffer
		}
		return copy(dst, h.inputReport[:]), usb.OK
	case class.HIDOutputReport:
		if len(dst) < 1 {
			return 0, usb.ShortBuffer
		}
		dst[0] = h.LED
		return 1, usb.OK
	}
	return 0, usb.Unsupported
}

func (h *ControlHarness) WriteReport(
	reportType, id uint8,
	data []byte,
) usb.Code {
	if reportType != class.HIDOutputReport || id != 0 || len(data) != 1 {
		return usb.Unsupported
	}
	if h.RejectReport {
		return usb.IOFailure
	}
	h.LED = data[0] & 31
	return usb.OK
}

func (h *ControlHarness) SetLineCoding(coding class.CDCLineCoding) usb.Code {
	if h.RejectCoding {
		return usb.IOFailure
	}
	h.Coding = coding
	return usb.OK
}

func (h *ControlHarness) SetControlLineState(dtr, rts bool) usb.Code {
	h.DTR, h.RTS = dtr, rts
	return usb.OK
}

func (h *ControlHarness) SendBreak(
	duration uint16,
) usb.Code {
	h.Break = duration
	return usb.OK
}

// controlBOTTransport owns only virtual storage transport state, not routing
// or endpoint HALT/PID; the controller has reset endpoints before BusReset.
type controlBOTTransport struct{ h *ControlHarness }

func (t *controlBOTTransport) ResetTransport() usb.Code {
	h := t.h
	h.BOTQueued, h.BOTTag, h.BOTResidue = false, 0, 0
	h.BOTResets++
	return usb.OK
}

func (t *controlBOTTransport) BusReset() usb.Code { return t.ResetTransport() }

func (h *ControlHarness) exchange(
	s usb.Setup,
	out []byte,
	status usb.Code,
) (int, usb.Code) {
	return h.Peer.Exchange(s, out, h.receive[:], status)
}

func (h *ControlHarness) recover(image usb.Image) usb.Code {
	h.Native.ResetController()
	if c := h.Engine.Reset(image, h.Peer.Now); c != usb.OK {
		return c
	}
	h.Peer.Now += 10000
	if c := h.Engine.Poll(h.Peer.Now); c != usb.OK {
		return c
	}
	if _, c := h.exchange(
		usb.Setup{Request: 5, Value: 9},
		nil,
		usb.OK,
	); c != usb.OK {
		return c
	}
	h.Peer.Now += 2000
	if c := h.Engine.Poll(h.Peer.Now); c != usb.OK {
		return c
	}
	_, c := h.exchange(usb.Setup{Request: 9, Value: 1}, nil, usb.OK)
	return c
}

// Cycle is a steady-state real class-control exchange with a seven-byte wire
// response independently checked against the application's communication state.
func (h *ControlHarness) Cycle() usb.Code {
	n, c := h.exchange(
		usb.Setup{RequestType: 0xa1, Request: 0x21, Index: 1, Length: 7},
		nil,
		usb.OK,
	)
	if c != usb.OK {
		return c
	}
	rate := uint32(
		h.receive[0],
	) | uint32(
		h.receive[1],
	)<<8 | uint32(
		h.receive[2],
	)<<16 | uint32(
		h.receive[3],
	)<<24
	if n != 7 || rate != h.Coding.Rate || h.receive[4] != h.Coding.StopBits ||
		h.receive[5] != h.Coding.Parity ||
		h.receive[6] != h.Coding.DataBits {
		return usb.IOFailure
	}
	return usb.OK
}

func (h *ControlHarness) Run() (uint32, usb.Code) {
	h.Stage = "control initialization"
	h.checks = 0
	if c := h.initialize(); c != usb.OK {
		return h.checks, c
	}
	h.Peer.Now = 10000
	if c := h.Engine.Poll(h.Peer.Now); c != usb.OK {
		return h.checks, c
	}
	h.Stage = "default enumeration and speed-qualified descriptors"
	n, c := h.exchange(
		usb.Setup{RequestType: 0x80, Request: 6, Value: 0x0100, Length: 64},
		nil,
		usb.OK,
	)
	if !h.check(
		c == usb.OK && n == 18 && h.receive[7] == 64 && h.Native.Address == 0,
	) {
		return h.checks, usb.IOFailure
	}
	n, c = h.exchange(
		usb.Setup{RequestType: 0x80, Request: 6, Value: 0x0200, Length: 9},
		nil,
		usb.OK,
	)
	if !h.check(
		c == usb.OK && n == 9 && h.receive[2] == 132 && h.receive[4] == 4,
	) {
		return h.checks, usb.IOFailure
	}
	n, c = h.exchange(
		usb.Setup{RequestType: 0x80, Request: 6, Value: 0x0200, Length: 132},
		nil,
		usb.OK,
	)
	if !h.check(
		c == usb.OK && n == 132 && h.receive[34] == 8 && h.receive[35] == 11,
	) {
		return h.checks, usb.IOFailure
	}
	n, c = h.exchange(
		usb.Setup{RequestType: 0x80, Request: 6, Value: 0x0600, Length: 10},
		nil,
		usb.OK,
	)
	if !h.check(c == usb.OK && n == 10 && h.receive[1] == 6) {
		return h.checks, usb.IOFailure
	}
	n, c = h.exchange(
		usb.Setup{RequestType: 0x80, Request: 6, Value: 0x0700, Length: 132},
		nil,
		usb.OK,
	)
	if !h.check(
		c == usb.OK && n == 132 && h.receive[1] == 7 && h.receive[90] == 0 &&
			h.receive[91] == 2,
	) {
		return h.checks, usb.IOFailure
	}
	h.Stage = "SET_ADDRESS failed status and old-address acknowledgment"
	_, c = h.exchange(usb.Setup{Request: 5, Value: 9}, nil, usb.IOFailure)
	if !h.check(
		c == usb.IOFailure && h.Native.Address == 0 &&
			h.Engine.Snapshot().Address == 0,
	) {
		return h.checks, usb.IOFailure
	}
	if _, c = h.Engine.Setup(
		usb.Setup{Request: 5, Value: 9},
		h.Peer.Now,
	); c != usb.OK {
		return h.checks, c
	}
	packet, c := h.Engine.Next(h.Peer.Now)
	if !h.check(
		c == usb.OK && packet.Stage == device.StatusStageIN && packet.Data1 && h.Native.Address == 0 &&
			h.Engine.Snapshot().Address == 0,
	) {
		return h.checks, usb.IOFailure
	}
	if c = h.Native.Issue(packet); c != usb.OK {
		return h.checks, c
	}
	if c = h.Engine.Ready(packet.Token, h.Peer.Now); c != usb.OK {
		return h.checks, c
	}
	actual, c := h.Native.Retire(packet.Token, nil)
	if c != usb.OK {
		return h.checks, c
	}
	if c = h.Engine.Complete(
		packet.Token,
		usb.OK,
		actual,
		h.Peer.Now,
	); c != usb.OK {
		return h.checks, c
	}
	if !h.check(
		h.Native.Address == 9 && h.Engine.Snapshot().Address == 9 &&
			h.Engine.Snapshot().Stage == device.Recovering,
	) {
		return h.checks, usb.IOFailure
	}
	h.Peer.Now += 1999
	if c = h.Engine.Poll(h.Peer.Now); c != usb.OK {
		return h.checks, c
	}
	if !h.check(h.Engine.Snapshot().Stage == device.Recovering) {
		return h.checks, usb.IOFailure
	}
	h.Peer.Now++
	if c = h.Engine.Poll(h.Peer.Now); c != usb.OK {
		return h.checks, c
	}
	if !h.check(h.Engine.Snapshot().Stage == device.Idle) {
		return h.checks, usb.IOFailure
	}
	h.Stage = "pre-status configuration and failed-status persistence"
	_, c = h.exchange(usb.Setup{Request: 9, Value: 1}, nil, usb.IOFailure)
	if !h.check(
		c == usb.IOFailure && h.Native.Configuration == 1 && h.Engine.Snapshot().Configuration == 1 &&
			h.Native.Current[6].Enabled,
	) {
		return h.checks, usb.IOFailure
	}
	n, c = h.exchange(
		usb.Setup{RequestType: 0x80, Request: 8, Length: 1},
		nil,
		usb.OK,
	)
	if !h.check(c == usb.OK && n == 1 && h.receive[0] == 1) {
		return h.checks, usb.IOFailure
	}
	h.Stage = "HID report, protocol and idle controls"
	n, c = h.exchange(
		usb.Setup{RequestType: 0x81, Request: 6, Value: 0x2100, Length: 9},
		nil,
		usb.OK,
	)
	if !h.check(
		c == usb.OK && n == 9 && h.receive[1] == 0x21 &&
			h.receive[7] == byte(len(KeyboardDescriptor)),
	) {
		return h.checks, usb.IOFailure
	}
	n, c = h.exchange(
		usb.Setup{RequestType: 0x81, Request: 6, Value: 0x2200, Length: 128},
		nil,
		usb.OK,
	)
	if !h.check(
		c == usb.OK && n == len(KeyboardDescriptor) && h.receive[n-1] == 0xc0,
	) {
		return h.checks, usb.IOFailure
	}
	n, c = h.exchange(
		usb.Setup{RequestType: 0xa1, Request: 1, Value: 0x0100, Length: 8},
		nil,
		usb.OK,
	)
	if !h.check(c == usb.OK && n == 8 && h.receive[0] == 0) {
		return h.checks, usb.IOFailure
	}
	_, c = h.exchange(
		usb.Setup{RequestType: 0x21, Request: 9, Value: 0x0200, Length: 1},
		[]byte{5},
		usb.OK,
	)
	if !h.check(c == usb.OK && h.LED == 5 && h.outputReport[0] == 5) {
		return h.checks, usb.IOFailure
	}
	h.RejectReport = true
	statuses := h.Peer.StatusPackets
	_, c = h.exchange(
		usb.Setup{RequestType: 0x21, Request: 9, Value: 0x0200, Length: 1},
		[]byte{2},
		usb.OK,
	)
	h.RejectReport = false
	if !h.check(
		c == usb.IOFailure && h.LED == 5 && h.Peer.StatusPackets == statuses,
	) {
		return h.checks, usb.IOFailure
	}
	_, c = h.exchange(
		usb.Setup{RequestType: 0xa1, Request: 11, Value: 0},
		nil,
		usb.IOFailure,
	)
	if !h.check(c == usb.IOFailure && h.HID.Protocol() == 0) {
		return h.checks, usb.IOFailure
	}
	n, c = h.exchange(
		usb.Setup{RequestType: 0xa1, Request: 3, Length: 1},
		nil,
		usb.OK,
	)
	if !h.check(c == usb.OK && n == 1 && h.receive[0] == 0) {
		return h.checks, usb.IOFailure
	}
	_, c = h.exchange(
		usb.Setup{RequestType: 0xa1, Request: 10, Value: 7 << 8},
		nil,
		usb.OK,
	)
	if c != usb.OK {
		return h.checks, c
	}
	n, c = h.exchange(
		usb.Setup{RequestType: 0xa1, Request: 2, Length: 1},
		nil,
		usb.OK,
	)
	if !h.check(c == usb.OK && n == 1 && h.receive[0] == 7) {
		return h.checks, usb.IOFailure
	}
	h.Stage = "CDC exact OUT acceptance and application state"
	coding := [7]byte{0x80, 0x25, 0, 0, 0, 0, 8}
	_, c = h.exchange(
		usb.Setup{RequestType: 0x21, Request: 0x20, Index: 1, Length: 7},
		coding[:],
		usb.OK,
	)
	if !h.check(
		c == usb.OK && h.Coding.Rate == 9600 && h.CDC.LineCoding == h.Coding,
	) {
		return h.checks, usb.IOFailure
	}
	if c = h.Cycle(); !h.check(c == usb.OK) {
		return h.checks, c
	}
	h.RejectCoding = true
	statuses = h.Peer.StatusPackets
	coding[0] = 0
	_, c = h.exchange(
		usb.Setup{RequestType: 0x21, Request: 0x20, Index: 1, Length: 7},
		coding[:],
		usb.OK,
	)
	h.RejectCoding = false
	if !h.check(
		c == usb.IOFailure && h.Coding.Rate == 9600 &&
			h.Peer.StatusPackets == statuses,
	) {
		return h.checks, usb.IOFailure
	}
	_, c = h.exchange(
		usb.Setup{RequestType: 0xa1, Request: 0x22, Value: 3, Index: 1},
		nil,
		usb.OK,
	)
	if !h.check(c == usb.OK && h.DTR && h.RTS) {
		return h.checks, usb.IOFailure
	}
	_, c = h.exchange(
		usb.Setup{RequestType: 0xa1, Request: 0x23, Value: 25, Index: 1},
		nil,
		usb.OK,
	)
	if !h.check(c == usb.OK && h.Break == 25) {
		return h.checks, usb.IOFailure
	}
	h.Stage = "BOT LUN/reset preserves native endpoint halt"
	h.BOTQueued = true
	h.BOTTag = 0x1234
	h.BOTResidue = 31
	if c = h.Native.SetHalt(0x84, true); c != usb.OK {
		return h.checks, c
	}
	h.Native.Current[9].Data1 = true
	n, c = h.exchange(
		usb.Setup{RequestType: 0xa1, Request: 0xfe, Index: 3, Length: 1},
		nil,
		usb.OK,
	)
	if !h.check(c == usb.OK && n == 1 && h.receive[0] == 1) {
		return h.checks, usb.IOFailure
	}
	_, c = h.exchange(
		usb.Setup{RequestType: 0xa1, Request: 0xff, Index: 3},
		nil,
		usb.OK,
	)
	if !h.check(
		c == usb.OK && !h.BOTQueued && h.BOTTag == 0 && h.BOTResidue == 0 && h.Native.Current[9].Halt &&
			h.Native.Current[9].Data1,
	) {
		return h.checks, usb.IOFailure
	}
	h.Stage = "alternate selection isolation and configuration reset"
	_, c = h.exchange(
		usb.Setup{RequestType: 1, Request: 11, Value: 1, Index: 2},
		nil,
		usb.OK,
	)
	if !h.check(
		c == usb.OK && !h.Native.Current[6].Enabled && !h.Native.Current[7].Enabled && h.Native.Current[9].Halt &&
			h.Native.Current[9].Data1,
	) {
		return h.checks, usb.IOFailure
	}
	_, c = h.exchange(usb.Setup{Request: 9, Value: 1}, nil, usb.OK)
	if !h.check(
		c == usb.OK && h.Native.Current[6].Enabled && !h.Native.Current[9].Halt &&
			!h.Native.Current[9].Data1,
	) {
		return h.checks, usb.IOFailure
	}
	_, c = h.exchange(
		usb.Setup{RequestType: 2, Request: 3, Value: 0, Index: 0x84},
		nil,
		usb.OK,
	)
	if c != usb.OK {
		return h.checks, c
	}
	n, c = h.exchange(
		usb.Setup{RequestType: 0x82, Request: 0, Index: 0x84, Length: 2},
		nil,
		usb.OK,
	)
	if !h.check(c == usb.OK && n == 2 && h.receive[0] == 1) {
		return h.checks, usb.IOFailure
	}
	_, c = h.exchange(
		usb.Setup{RequestType: 2, Request: 1, Value: 0, Index: 0x84},
		nil,
		usb.OK,
	)
	if !h.check(
		c == usb.OK && !h.Native.Current[9].Halt &&
			h.Native.ToggleRestarts != 0,
	) {
		return h.checks, usb.IOFailure
	}
	h.Stage = "activation rejection and coherent rollback"
	h.Native.PrepareError = usb.Exhausted
	_, c = h.exchange(
		usb.Setup{RequestType: 1, Request: 11, Value: 1, Index: 2},
		nil,
		usb.OK,
	)
	h.Native.PrepareError = usb.OK
	if !h.check(
		c == usb.Exhausted && h.Native.Current[6].Enabled &&
			h.Engine.Snapshot().Configuration == 1,
	) {
		return h.checks, usb.IOFailure
	}
	h.Native.CommitError = usb.IOFailure
	_, c = h.exchange(
		usb.Setup{RequestType: 1, Request: 11, Value: 1, Index: 2},
		nil,
		usb.OK,
	)
	h.Native.CommitError = usb.OK
	if !h.check(
		c == usb.IOFailure && h.Native.Current[6].Enabled &&
			h.Engine.Snapshot().Configuration == 1,
	) {
		return h.checks, usb.IOFailure
	}
	n, c = h.exchange(
		usb.Setup{RequestType: 0x81, Request: 10, Index: 2, Length: 1},
		nil,
		usb.OK,
	)
	if !h.check(c == usb.OK && n == 1 && h.receive[0] == 0) {
		return h.checks, usb.IOFailure
	}
	h.Stage = "control IN termination and segmented OUT"
	zeroPackets := h.Peer.ZeroPackets
	n, c = h.exchange(
		usb.Setup{RequestType: 0xc0, Request: 0x55, Length: 65},
		nil,
		usb.OK,
	)
	if !h.check(
		c == usb.OK && n == 64 && h.Peer.ZeroPackets == zeroPackets+1 &&
			h.receive[63] == 63,
	) {
		return h.checks, usb.IOFailure
	}
	zeroPackets = h.Peer.ZeroPackets
	n, c = h.exchange(
		usb.Setup{RequestType: 0xc0, Request: 0x55, Length: 64},
		nil,
		usb.OK,
	)
	if !h.check(c == usb.OK && n == 64 && h.Peer.ZeroPackets == zeroPackets) {
		return h.checks, usb.IOFailure
	}
	_, c = h.exchange(
		usb.Setup{RequestType: 0x40, Request: 0x56, Length: 65},
		h.vendorOUT[:],
		usb.OK,
	)
	if !h.check(c == usb.OK && h.VendorChecksum == 2080) {
		return h.checks, usb.IOFailure
	}
	h.Stage = "replacement SETUP rejects old native completion"
	_, c = h.exchange(usb.Setup{Request: 9, Value: 0}, nil, usb.OK)
	if c != usb.OK {
		return h.checks, c
	}
	_, c = h.Engine.Setup(usb.Setup{Request: 5, Value: 17}, h.Peer.Now)
	if c != usb.OK {
		return h.checks, c
	}
	packet, c = h.Engine.Next(h.Peer.Now)
	if c != usb.OK {
		return h.checks, c
	}
	if c = h.Native.Issue(packet); c != usb.OK {
		return h.checks, c
	}
	n, c = h.exchange(
		usb.Setup{RequestType: 0x80, Request: 8, Length: 1},
		nil,
		usb.OK,
	)
	if !h.check(
		c == usb.OK && n == 1 && h.Native.Address == 9 &&
			!h.Native.NativePending,
	) {
		return h.checks, usb.IOFailure
	}
	c = h.Engine.Complete(packet.Token, usb.OK, 0, h.Peer.Now)
	if !h.check(c == usb.Stale && h.Native.Address == 9) {
		return h.checks, usb.IOFailure
	}
	_, c = h.exchange(usb.Setup{Request: 9, Value: 1}, nil, usb.OK)
	if c != usb.OK {
		return h.checks, c
	}
	h.Stage = "control deadline retirement and fault quarantine"
	_, c = h.Engine.Setup(
		usb.Setup{RequestType: 0xc0, Request: 0x55, Length: 64},
		h.Peer.Now,
	)
	if c != usb.OK {
		return h.checks, c
	}
	packet, c = h.Engine.Next(h.Peer.Now)
	if c != usb.OK {
		return h.checks, c
	}
	if c = h.Native.Issue(packet); c != usb.OK {
		return h.checks, c
	}
	h.Peer.Now += 500001
	c = h.Engine.Poll(h.Peer.Now)
	if !h.check(
		c == usb.TimedOut && !h.Native.NativePending &&
			h.Engine.Snapshot().Stage == device.Stalled,
	) {
		return h.checks, usb.IOFailure
	}
	c = h.Engine.Complete(packet.Token, usb.OK, 64, h.Peer.Now)
	if !h.check(c == usb.Stale) {
		return h.checks, usb.IOFailure
	}
	h.Native.CommitError = usb.IOFailure
	h.Native.RollbackError = usb.IOFailure
	_, c = h.exchange(
		usb.Setup{RequestType: 1, Request: 11, Value: 1, Index: 2},
		nil,
		usb.OK,
	)
	if !h.check(
		c == usb.AdapterFault && h.Engine.Snapshot().Stage == device.Faulted,
	) {
		return h.checks, usb.IOFailure
	}
	h.Stage = "bus-master recovery and high-speed activation"
	if c = h.recover(h.Images.High); c != usb.OK {
		return h.checks, c
	}
	if !h.check(
		h.Native.Current[6].Descriptor.MaxPacketSize == 512 && h.HID.Protocol() == 1 && !h.DTR &&
			!h.RTS,
	) {
		return h.checks, usb.IOFailure
	}
	n, c = h.exchange(
		usb.Setup{RequestType: 0x80, Request: 6, Value: 0x0700, Length: 132},
		nil,
		usb.OK,
	)
	if !h.check(
		c == usb.OK && n == 132 && h.receive[1] == 7 && h.receive[90] == 64 &&
			h.receive[91] == 0,
	) {
		return h.checks, usb.IOFailure
	}
	h.Stage = "suspend is orthogonal to active configuration"
	if c = h.Engine.SetSuspended(true, h.Peer.Now); c != usb.OK {
		return h.checks, c
	}
	if !h.check(
		h.Engine.Snapshot().Suspended && h.Engine.Snapshot().Address == 9 &&
			h.Engine.Snapshot().Configuration == 1,
	) {
		return h.checks, usb.IOFailure
	}
	if c = h.Engine.SetSuspended(false, h.Peer.Now); c != usb.OK {
		return h.checks, c
	}
	h.Peer.Now += 10000
	if c = h.Engine.Poll(h.Peer.Now); c != usb.OK {
		return h.checks, c
	}
	if c = h.Cycle(); !h.check(c == usb.OK) {
		return h.checks, c
	}
	if c = h.resumeProcessingBudget(); c != usb.OK {
		return h.checks, c
	}
	h.Stage = "complete"
	return h.checks, usb.OK
}
