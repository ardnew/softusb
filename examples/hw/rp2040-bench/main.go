//go:build rp2040

// Package main implements a Full-Speed USB 2.01 Bulk + Isochronous throughput
// benchmark device for RP2040 powered by softusb/device.Engine and softusb/usb.
//
// Build and flash via J-Link SWD:
//
//	tinygo build -target=pico -serial=none -o rp2040-bench.elf ./examples/hw/rp2040-bench
//	JLinkExe -device RP2040_M0_0 -if SWD -speed 4000 -autoconnect 1 -CommandFile flash.jlink
package main

import (
	"device/rp"
	"machine"
	"runtime/volatile"
	"unsafe"

	"github.com/ardnew/softusb/device"
	"github.com/ardnew/softusb/usb"
)

const (
	vid uint16 = 0x1209
	pid uint16 = 0x50F1

	vendorCodeWebUSB uint8 = 0x01
	vendorCodeMSOS20 uint8 = 0x02

	ep1MPS = 64
	ep2MPS = 256

	dpramBase = 0x50100000

	// DPRAM buffer offsets (64-byte aligned, >= 0x100).
	offEP0    = 0x100 // 64 B shared EP0 IN/OUT
	offEP1Out = 0x180 // 64 B Bulk OUT
	offEP1In  = 0x1C0 // 64 B Bulk IN
	offEP2Out = 0x200 // 256 B ISO OUT
	offEP2In  = 0x300 // 256 B ISO IN

	// Endpoint control register bits (RP2040 §4.1.2.5.1).
	epCtrlEnable    = 1 << 31
	epCtrlIntPerBuf = 1 << 29
	epCtrlTypeISO   = 1 << 26
	epCtrlTypeBulk  = 2 << 26

	// Buffer control register bits (RP2040 §4.1.2.5.2).
	bufCtrlAvail = 1 << 10
	bufCtrlStall = 1 << 11
	bufCtrlPID1  = 1 << 13
	bufCtrlFull  = 1 << 15
	bufCtrlLenM  = 0x03FF
)

// dpramLayout maps the RP2040 4 KB USB dual-port SRAM at 0x50100000.
type dpramLayout struct {
	setup   [8]volatile.Register8
	epCtrl  [15]struct{ in, out volatile.Register32 }
	bufCtrl [16]struct{ in, out volatile.Register32 }
	data    [4096 - 0x100]uint8
}

var dpram = (*dpramLayout)(unsafe.Pointer(uintptr(dpramBase)))

func nowUS() uint64 {
	// RP2040 TIMERAWL/TIMERAWH is a monotonic 1 MHz microsecond counter.
	hi := uint64(rp.TIMER.TIMERAWH.Get())
	lo := uint64(rp.TIMER.TIMERAWL.Get())
	return (hi << 32) | lo
}

func dpramSlice(offset, length int) []byte {
	return dpram.data[offset-0x100 : offset-0x100+length]
}

// armBuf writes the buffer control register respecting RP2040-E2 (write config,
// wait >=3 USB clock cycles, then set AVAILABLE_0).
func armBuf(reg *volatile.Register32, val uint32) {
	reg.Set(val)
	for i := 0; i < 6; i++ {
		reg.Get()
	}
	reg.Set(val | bufCtrlAvail)
}

// rp2040HW implements device.Hardware for the RP2040 USB controller.
type rp2040HW struct {
	pendingBulk bool
	pendingISO  bool
	activeBulk  bool
	activeISO   bool
	halted      [4]bool // 0=EP1 OUT, 1=EP1 IN, 2=EP2 OUT, 3=EP2 IN

	ep1OutPID uint32
	ep1InPID  uint32
	ep1Seq    uint8
	ep2Seq    uint8

	ep0Active bool
	ep0Pkt    device.Packet
}

func (h *rp2040HW) AbortControl() usb.Code {
	dpram.bufCtrl[0].in.Set(0)
	dpram.bufCtrl[0].out.Set(0)
	rp.USBCTRL_REGS.BUFF_STATUS.Set(0x03)
	h.ep0Active = false
	return usb.OK
}

func (h *rp2040HW) Prepare(act device.Activation) usb.Code {
	var wantBulk, wantISO bool
	for _, ep := range act.Endpoints {
		switch ep.Descriptor.Address {
		case 0x01, 0x81:
			wantBulk = true
		case 0x02, 0x82:
			wantISO = true
		}
	}
	h.pendingBulk = wantBulk
	h.pendingISO = wantISO
	return usb.OK
}

func (h *rp2040HW) Commit() usb.Code {
	if h.pendingBulk && !h.activeBulk {
		h.enableBulkEP1()
	} else if !h.pendingBulk && h.activeBulk {
		h.disableBulkEP1()
	}
	if h.pendingISO && !h.activeISO {
		h.enableISOEP2()
	} else if !h.pendingISO && h.activeISO {
		h.disableISOEP2()
	}
	h.activeBulk = h.pendingBulk
	h.activeISO = h.pendingISO
	return usb.OK
}

func (h *rp2040HW) Rollback() usb.Code {
	h.pendingBulk = h.activeBulk
	h.pendingISO = h.activeISO
	return usb.OK
}

func (h *rp2040HW) SetAddress(addr uint8) usb.Code {
	rp.USBCTRL_REGS.ADDR_ENDP.Set(uint32(addr & 0x7F))
	return usb.OK
}

func epHaltIndex(addr usb.EndpointAddress) (int, bool) {
	switch addr {
	case 0x01:
		return 0, true
	case 0x81:
		return 1, true
	case 0x02:
		return 2, true
	case 0x82:
		return 3, true
	default:
		return -1, false
	}
}

func (h *rp2040HW) SetHalt(addr usb.EndpointAddress, halt bool) usb.Code {
	idx, ok := epHaltIndex(addr)
	if !ok {
		return usb.Unsupported
	}
	h.halted[idx] = halt
	switch addr {
	case 0x01:
		if halt {
			dpram.bufCtrl[1].out.Set(bufCtrlStall)
		} else {
			h.ep1OutPID = 0
			h.armEP1Out()
		}
	case 0x81:
		if halt {
			dpram.bufCtrl[1].in.Set(bufCtrlStall)
		} else {
			h.ep1InPID = 0
			h.armEP1In()
		}
	}
	return usb.OK
}

func (h *rp2040HW) Halted(addr usb.EndpointAddress) (bool, usb.Code) {
	idx, ok := epHaltIndex(addr)
	if !ok {
		return false, usb.Unsupported
	}
	return h.halted[idx], usb.OK
}

func (h *rp2040HW) Frame(usb.EndpointAddress) (uint16, usb.Code) {
	return uint16(rp.USBCTRL_REGS.SOF_RD.Get() & 0x07FF), usb.OK
}

func (h *rp2040HW) TestModeSupported(uint8) bool { return false }
func (h *rp2040HW) TestMode(uint8) usb.Code      { return usb.Unsupported }

func (h *rp2040HW) enableBulkEP1() {
	h.ep1OutPID = 0
	h.ep1InPID = 0
	h.halted[0] = false
	h.halted[1] = false
	dpram.bufCtrl[1].out.Set(0)
	dpram.bufCtrl[1].in.Set(0)
	dpram.epCtrl[0].out.Set(epCtrlEnable | epCtrlIntPerBuf | epCtrlTypeBulk | offEP1Out)
	dpram.epCtrl[0].in.Set(epCtrlEnable | epCtrlIntPerBuf | epCtrlTypeBulk | offEP1In)
	buf := dpramSlice(offEP1In, ep1MPS)
	for i := range buf {
		buf[i] = byte(i)
	}
	h.armEP1Out()
	h.armEP1In()
}

func (h *rp2040HW) disableBulkEP1() {
	dpram.epCtrl[0].out.Set(0)
	dpram.epCtrl[0].in.Set(0)
	dpram.bufCtrl[1].out.Set(0)
	dpram.bufCtrl[1].in.Set(0)
}

func (h *rp2040HW) enableISOEP2() {
	h.halted[2] = false
	h.halted[3] = false
	dpram.bufCtrl[2].out.Set(0)
	dpram.bufCtrl[2].in.Set(0)
	dpram.epCtrl[1].out.Set(epCtrlEnable | epCtrlIntPerBuf | epCtrlTypeISO | offEP2Out)
	dpram.epCtrl[1].in.Set(epCtrlEnable | epCtrlIntPerBuf | epCtrlTypeISO | offEP2In)
	buf := dpramSlice(offEP2In, ep2MPS)
	for i := range buf {
		buf[i] = byte(i)
	}
	h.armEP2Out()
	h.armEP2In()
}

func (h *rp2040HW) disableISOEP2() {
	dpram.epCtrl[1].out.Set(0)
	dpram.epCtrl[1].in.Set(0)
	dpram.bufCtrl[2].out.Set(0)
	dpram.bufCtrl[2].in.Set(0)
}

func (h *rp2040HW) armEP1Out() {
	armBuf(&dpram.bufCtrl[1].out, h.ep1OutPID|ep1MPS)
	h.ep1OutPID ^= bufCtrlPID1
}

func (h *rp2040HW) armEP1In() {
	dpram.data[offEP1In-0x100] = h.ep1Seq
	h.ep1Seq++
	armBuf(&dpram.bufCtrl[1].in, h.ep1InPID|bufCtrlFull|ep1MPS)
	h.ep1InPID ^= bufCtrlPID1
}

func (h *rp2040HW) armEP2Out() {
	armBuf(&dpram.bufCtrl[2].out, ep2MPS)
}

func (h *rp2040HW) armEP2In() {
	dpram.data[offEP2In-0x100] = h.ep2Seq
	h.ep2Seq++
	armBuf(&dpram.bufCtrl[2].in, bufCtrlFull|ep2MPS)
}

func (h *rp2040HW) stallEP0() {
	h.ep0Active = false
	rp.USBCTRL_REGS.EP_STALL_ARM.Set(rp.USBCTRL_REGS_EP_STALL_ARM_EP0_IN | rp.USBCTRL_REGS_EP_STALL_ARM_EP0_OUT)
	dpram.bufCtrl[0].in.Set(bufCtrlStall)
	dpram.bufCtrl[0].out.Set(bufCtrlStall)
}

// benchHandler implements device.Handler for WebUSB GET_URL and MS OS 2.0 vendor requests.
type benchHandler struct {
	urlDesc    []byte
	msos20Desc []byte
}

func (b *benchHandler) Control(s usb.Setup, _ []byte) (device.Reply, usb.Code) {
	if (s.RequestType>>5)&0x03 != 2 { // Vendor request type
		return device.Reply{}, usb.Unsupported
	}
	if s.Request == vendorCodeWebUSB && s.Index == usb.WebUSBRequestGetURL && s.Value == 1 {
		return device.Reply{Kind: device.DataIN, Data: b.urlDesc}, usb.OK
	}
	if s.Request == vendorCodeMSOS20 && s.Index == usb.MSOS20RequestGetDescriptorSet {
		return device.Reply{Kind: device.DataIN, Data: b.msos20Desc}, usb.OK
	}
	return device.Reply{}, usb.Unsupported
}

func (b *benchHandler) ControlOUT(usb.Setup, []byte) usb.Code { return usb.Unsupported }
func (b *benchHandler) BusReset() usb.Code                    { return usb.OK }

func buildImage() (usb.Image, []byte, []byte) {
	devDesc := []byte{
		18, 0x01,
		0x01, 0x02, // bcdUSB = 2.01 (required for BOS)
		0x00, 0x00, 0x00,
		64,
		byte(vid & 0xFF), byte(vid >> 8),
		byte(pid & 0xFF), byte(pid >> 8),
		0x00, 0x01,
		1, 2, 3,
		1,
	}

	const totalLen = 9 + (9 + 7 + 7) + (9 + 7 + 7 + 7 + 7)
	cfgDesc := []byte{
		9, 0x02, byte(totalLen), byte(totalLen >> 8),
		1, 1, 0, 0x80, 250,

		// IF 0, Alt 0: Vendor Bulk IN/OUT (zero ISO bandwidth)
		9, 0x04, 0, 0, 2, 0xFF, 0x00, 0x00, 0,
		7, 0x05, 0x01, 0x02, ep1MPS, 0, 0,
		7, 0x05, 0x81, 0x02, ep1MPS, 0, 0,

		// IF 0, Alt 1: Vendor Bulk IN/OUT + ISO IN/OUT (256 B @ 1 ms)
		9, 0x04, 0, 1, 4, 0xFF, 0x00, 0x00, 0,
		7, 0x05, 0x01, 0x02, ep1MPS, 0, 0,
		7, 0x05, 0x81, 0x02, ep1MPS, 0, 0,
		7, 0x05, 0x02, 0x01, byte(ep2MPS & 0xFF), byte(ep2MPS >> 8), 1,
		7, 0x05, 0x82, 0x01, byte(ep2MPS & 0xFF), byte(ep2MPS >> 8), 1,
	}

	// MS OS 2.0 WinUSB descriptor set built with softusb/usb.
	var cid [20]byte
	_ = usb.MSOS20WinUSBCompatibleID().MarshalTo(cid[:])
	var msBuf [64]byte
	msN, _ := usb.MarshalMSOS20DescriptorSet(msBuf[:], usb.MSOS20Windows81, cid[:])
	msos20Desc := append([]byte(nil), msBuf[:msN]...)

	// WebUSB URL descriptor built with softusb/usb.
	var urlBuf [64]byte
	urlN, _ := usb.EncodeWebUSBURL(urlBuf[:], usb.WebUSBSchemeHTTP, "127.0.0.1:8080/")
	urlDesc := append([]byte(nil), urlBuf[:urlN]...)

	// BOS descriptor built with softusb/usb.
	var wcap [24]byte
	_ = usb.WebUSBPlatformCapability{
		Version:     usb.WebUSBVersion,
		VendorCode:  vendorCodeWebUSB,
		LandingPage: 1,
	}.MarshalTo(wcap[:])
	var mcap [28]byte
	_ = usb.MSOS20PlatformCapability{
		WindowsVersion:      usb.MSOS20Windows81,
		DescriptorSetLength: uint16(len(msos20Desc)),
		VendorCode:          vendorCodeMSOS20,
	}.MarshalTo(mcap[:])
	var bosBuf [96]byte
	bosN, _ := usb.MarshalBOS(bosBuf[:], wcap[:], mcap[:])
	bosDesc := append([]byte(nil), bosBuf[:bosN]...)

	utf16 := func(s string) []byte {
		out := make([]byte, 2+2*len(s))
		out[0] = byte(len(out))
		out[1] = 0x03
		for i := 0; i < len(s); i++ {
			out[2+2*i] = s[i]
		}
		return out
	}

	img := usb.Image{
		Speed:          usb.Full,
		Device:         devDesc,
		Configurations: [][]byte{cfgDesc},
		BOS:            bosDesc,
		Languages:      []byte{4, 0x03, 0x09, 0x04},
		Strings: []usb.LocalizedString{
			{Index: 1, Language: 0x0409, Data: utf16("softusb")},
			{Index: 2, Language: 0x0409, Data: utf16("RP2040 WebBench")},
			{Index: 3, Language: 0x0409, Data: utf16("0001")},
		},
	}
	return img, urlDesc, msos20Desc
}

func pumpEP0(eng *device.Engine, hw *rp2040HW) {
	if hw.ep0Active {
		return
	}
	now := nowUS()
	pkt, code := eng.Next(now)
	if code != usb.OK {
		return
	}
	var pid uint32
	if pkt.Data1 {
		pid = bufCtrlPID1
	}
	switch pkt.Stage {
	case device.DataStageIN, device.StatusStageIN:
		n := len(pkt.Data)
		if n > 0 {
			copy(dpramSlice(offEP0, n), pkt.Data)
		}
		hw.ep0Pkt = pkt
		hw.ep0Active = true
		armBuf(&dpram.bufCtrl[0].in, pid|bufCtrlFull|uint32(n))
		_ = eng.Ready(pkt.Token, nowUS())
	case device.DataStageOUT, device.StatusStageOUT:
		n := len(pkt.Data)
		hw.ep0Pkt = pkt
		hw.ep0Active = true
		armBuf(&dpram.bufCtrl[0].out, pid|uint32(n))
		_ = eng.Ready(pkt.Token, nowUS())
	case device.Stalled:
		hw.stallEP0()
	}
}

func initUSBController() {
	rp.RESETS.RESET.SetBits(rp.RESETS_RESET_USBCTRL)
	rp.RESETS.RESET.ClearBits(rp.RESETS_RESET_USBCTRL)
	for !rp.RESETS.RESET_DONE.HasBits(rp.RESETS_RESET_DONE_USBCTRL) {
	}

	base := (*[1024]volatile.Register32)(unsafe.Pointer(uintptr(dpramBase)))
	for i := range base {
		base[i].Set(0)
	}

	rp.USBCTRL_REGS.USB_MUXING.Set(rp.USBCTRL_REGS_USB_MUXING_TO_PHY | rp.USBCTRL_REGS_USB_MUXING_SOFTCON)
	rp.USBCTRL_REGS.USB_PWR.Set(rp.USBCTRL_REGS_USB_PWR_VBUS_DETECT | rp.USBCTRL_REGS_USB_PWR_VBUS_DETECT_OVERRIDE_EN)
	rp.USBCTRL_REGS.MAIN_CTRL.Set(rp.USBCTRL_REGS_MAIN_CTRL_CONTROLLER_EN)
	rp.USBCTRL_REGS.SIE_CTRL.Set(rp.USBCTRL_REGS_SIE_CTRL_EP0_INT_1BUF)
	rp.USBCTRL_REGS.INTE.Set(
		rp.USBCTRL_REGS_INTE_BUFF_STATUS |
			rp.USBCTRL_REGS_INTE_BUS_RESET |
			rp.USBCTRL_REGS_INTE_SETUP_REQ,
	)
	rp.USBCTRL_REGS.SIE_CTRL.SetBits(rp.USBCTRL_REGS_SIE_CTRL_PULLUP_EN)
}

func main() {
	led := machine.LED
	led.Configure(machine.PinConfig{Mode: machine.PinOutput})
	led.High()

	img, urlDesc, msos20Desc := buildImage()
	hw := &rp2040HW{}
	handler := &benchHandler{urlDesc: urlDesc, msos20Desc: msos20Desc}

	var outBuf [64]byte
	var replyBuf [64]byte
	var ifaces, propIfaces [2]device.InterfaceSetting
	var eps, propEps [6]device.Endpoint

	var eng device.Engine
	if c := eng.Init(img, handler, hw, device.Storage{
		OUT:                outBuf[:],
		Reply:              replyBuf[:],
		Interfaces:         ifaces[:],
		ProposedInterfaces: propIfaces[:],
		Endpoints:          eps[:],
		ProposedEndpoints:  propEps[:],
	}); c != usb.OK {
		for {
		}
	}

	initUSBController()

	var pktCount uint32
	for {
		ints := rp.USBCTRL_REGS.INTS.Get()

		if ints&rp.USBCTRL_REGS_INTS_BUS_RESET != 0 {
			rp.USBCTRL_REGS.SIE_STATUS.Set(rp.USBCTRL_REGS_SIE_STATUS_BUS_RESET)
			_ = eng.Reset(img, nowUS())
			continue
		}

		if ints&rp.USBCTRL_REGS_INTS_SETUP_REQ != 0 {
			rp.USBCTRL_REGS.SIE_STATUS.Set(rp.USBCTRL_REGS_SIE_STATUS_SETUP_REC)
			rp.USBCTRL_REGS.BUFF_STATUS.Set(0x03)
			var raw [8]byte
			for i := range raw {
				raw[i] = dpram.setup[i].Get()
			}
			setup, sc := usb.DecodeSetup(raw[:])
			if sc == usb.OK {
				if _, c := eng.Setup(setup, nowUS()); c != usb.OK {
					hw.stallEP0()
				} else {
					pumpEP0(&eng, hw)
				}
			} else {
				hw.stallEP0()
			}
		}

		if ints&rp.USBCTRL_REGS_INTS_BUFF_STATUS != 0 {
			bs := rp.USBCTRL_REGS.BUFF_STATUS.Get()
			rp.USBCTRL_REGS.BUFF_STATUS.Set(bs)

			if bs&(1<<0) != 0 && hw.ep0Active { // EP0 IN done
				n := int(dpram.bufCtrl[0].in.Get() & bufCtrlLenM)
				tok := hw.ep0Pkt.Token
				hw.ep0Active = false
				_ = eng.Complete(tok, usb.OK, n, nowUS())
				pumpEP0(&eng, hw)
			}
			if bs&(1<<1) != 0 && hw.ep0Active { // EP0 OUT done
				n := int(dpram.bufCtrl[0].out.Get() & bufCtrlLenM)
				if n > len(hw.ep0Pkt.Data) {
					n = len(hw.ep0Pkt.Data)
				}
				if n > 0 {
					copy(hw.ep0Pkt.Data[:n], dpramSlice(offEP0, n))
				}
				tok := hw.ep0Pkt.Token
				hw.ep0Active = false
				_ = eng.Complete(tok, usb.OK, n, nowUS())
				pumpEP0(&eng, hw)
			}
			if bs&(1<<2) != 0 { // EP1 IN (Bulk source)
				hw.armEP1In()
				pktCount++
			}
			if bs&(1<<3) != 0 { // EP1 OUT (Bulk sink)
				hw.armEP1Out()
				pktCount++
			}
			if bs&(1<<4) != 0 { // EP2 IN (ISO source)
				hw.armEP2In()
				pktCount++
			}
			if bs&(1<<5) != 0 { // EP2 OUT (ISO sink)
				hw.armEP2Out()
				pktCount++
			}

			if pktCount&0x3FF == 0 && pktCount != 0 {
				led.Set(!led.Get())
			}
		}

		// Keep engine deadlines / recovery window advancing.
		_ = eng.Poll(nowUS())
	}
}
