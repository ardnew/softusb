package sim

import (
	"github.com/ardnew/softusb/device"
	"github.com/ardnew/softusb/usb"
)

func (h *ControlHarness) resumeProcessingBudget() usb.Code {
	h.Stage = "resume recovery preserves remaining processing time"
	started := h.Peer.Now
	setup := usb.Setup{RequestType: 0x21, Request: 10}
	if _, code := h.Engine.Setup(setup, started); code != usb.OK {
		return code
	}
	if code := h.Engine.SetSuspended(true, started+49999); code != usb.OK {
		return code
	}
	if code := h.Engine.SetSuspended(false, started+1049999); code != usb.OK {
		return code
	}
	if _, code := h.Engine.Next(started + 1059998); !h.check(code == usb.Busy) {
		return usb.IOFailure
	}
	packet, code := h.Engine.Next(started + 1059999)
	if code != usb.OK {
		return code
	}
	if code = h.Native.Issue(packet); code != usb.OK {
		return code
	}
	if code = h.Engine.Ready(packet.Token, started+1060000); code != usb.OK {
		return code
	}
	actual, code := h.Native.Retire(packet.Token, nil)
	if code != usb.OK {
		return code
	}
	h.Peer.Now = started + 1060001
	code = h.Engine.Complete(packet.Token, usb.OK, actual, h.Peer.Now)
	h.Peer.StatusPackets++
	if !h.check(
		code == usb.OK && h.Engine.Snapshot().Stage == device.Idle && h.Engine.Snapshot().Configuration == 1 &&
			!h.Native.NativePending,
	) {
		return usb.IOFailure
	}

	h.Stage = "repeated suspension does not duplicate recovery time"
	started = h.Peer.Now
	if _, code = h.Engine.Setup(setup, started); code != usb.OK {
		return code
	}
	if code = h.Engine.SetSuspended(true, started+100); code != usb.OK {
		return code
	}
	if code = h.Engine.SetSuspended(false, started+200); code != usb.OK {
		return code
	}
	if code = h.Engine.SetSuspended(true, started+300); code != usb.OK {
		return code
	}
	if code = h.Engine.SetSuspended(false, started+1000); code != usb.OK {
		return code
	}
	packet, code = h.Engine.Next(started + 11000)
	if code != usb.OK {
		return code
	}
	if code = h.Native.Issue(packet); code != usb.OK {
		return code
	}
	h.Peer.Now = started + 60901
	code = h.Engine.Ready(packet.Token, h.Peer.Now)
	if !h.check(
		code == usb.TimedOut && h.Engine.Snapshot().Stage == device.Stalled &&
			!h.Native.NativePending,
	) {
		return usb.IOFailure
	}
	code = h.Cycle()
	if !h.check(code == usb.OK) {
		return code
	}
	return usb.OK
}
