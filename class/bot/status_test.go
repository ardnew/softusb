package bot

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestCSWRetirementGatesNextCBWAndPreservesFailure(t *testing.T) {
	m := newModelLink(t, Plan{})
	var cbw [CBWSize]byte
	mustCode(t, (CBW{CDBLength: 1}).MarshalTo(cbw[:]), usb.OK)
	mustCode(t, m.device.ReceiveCBW(cbw[:]), usb.OK)
	var status [CSWSize]byte
	offer, code := m.device.Next(DataIn, status[:])
	mustCode(t, code, usb.OK)
	mustCode(t, m.device.ReceiveCBW(cbw[:]), usb.Busy)
	mustCode(
		t,
		m.device.Complete(
			offer.Token,
			usb.Result{Bytes: 5, Status: usb.Cancelled, Cause: -9},
		),
		usb.OK,
	)
	snapshot := m.device.Snapshot()
	if snapshot.State != Recovery || snapshot.LastError != usb.Cancelled ||
		snapshot.NativeCause != -9 {
		t.Fatal(
			"failed status reopened transport or rewrote native outcome",
			snapshot,
		)
	}
	mustCode(t, m.device.ReceiveCBW(cbw[:]), usb.Busy)
	mustCode(t, m.device.ResetTransport(), usb.OK)
	mustCode(t, m.device.ClearHalt(DataIn), usb.OK)
	mustCode(t, m.device.ClearHalt(DataOut), usb.OK)
	mustCode(t, m.device.ReceiveCBW(cbw[:]), usb.OK)
	offer, code = m.device.Next(DataIn, status[:])
	mustCode(t, code, usb.OK)
	mustCode(
		t,
		m.device.Complete(offer.Token, usb.Result{Bytes: CSWSize}),
		usb.OK,
	)
	if m.device.Snapshot().State != Ready {
		t.Fatal("complete CSW failed to reopen next CBW")
	}
}
