package host

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func testView(t *testing.T) usb.ConfigView {
	t.Helper()
	data := []byte{
		9, 2, 64, 0, 2, 7, 0, 128, 50,
		9, 4, 0, 0, 1, 255, 0, 0, 0, 7, 5, 0x81, 2, 64, 0, 0,
		9, 4, 0, 1, 1, 255, 0, 0, 0, 7, 5, 0x82, 2, 64, 0, 0,
		9, 4, 1, 0, 1, 255, 0, 0, 0, 7, 5, 0x03, 2, 64, 0, 0,
	}
	// Header is wTotalLength, not the capacity of its backing storage.
	data[2] = byte(len(data))
	if c := usb.ValidateGeneratedConfig(data, usb.Full); c != usb.OK {
		t.Fatal(c)
	}
	v, c := usb.ParseConfig(data, usb.Full)
	if c != usb.OK {
		t.Fatal(c)
	}
	return v
}

func TestAddressReuseAndAlternateIsolation(t *testing.T) {
	var state State
	var a [3]AttachmentRecord
	var i [4]InterfaceRecord
	var e [4]EndpointRecord
	if c := state.Init(a[:], i[:], e[:]); c != usb.OK {
		t.Fatal(c)
	}
	first, c := state.Attach(1, 4, usb.Full)
	if c != usb.OK {
		t.Fatal(c)
	}
	other, c := state.Attach(2, 4, usb.Full)
	if c != usb.OK {
		t.Fatal(c)
	}
	if _, c = state.Attach(1, 4, usb.Full); c != usb.Busy {
		t.Fatal(c)
	}
	view := testView(t)
	if c = state.ObserveConfiguration(first, 7); c != usb.OK {
		t.Fatal(c)
	}
	zero, c := state.ObserveClaim(first, view, 0, 0)
	if c != usb.OK {
		t.Fatal(c)
	}
	one, c := state.ObserveClaim(first, view, 1, 0)
	if c != usb.OK {
		t.Fatal(c)
	}
	old, c := state.Bind(zero, view, 0x81)
	if c != usb.OK {
		t.Fatal(c)
	}
	unrelated, c := state.Bind(one, view, 3)
	if c != usb.OK {
		t.Fatal(c)
	}
	next, c := state.ObserveAlternate(zero, view, 1)
	if c != usb.OK {
		t.Fatal(c)
	}
	if c = state.ValidateEndpoint(old); c != usb.Stale {
		t.Fatal(c)
	}
	if c = state.ValidateEndpoint(unrelated); c != usb.OK {
		t.Fatal(c)
	}
	if _, c = state.Bind(next, view, 0x81); c != usb.Malformed {
		t.Fatal(c)
	}
	current, c := state.Bind(next, view, 0x82)
	if c != usb.OK {
		t.Fatal(c)
	}
	if c = state.Detach(first); c != usb.OK {
		t.Fatal(c)
	}
	reused, c := state.Attach(1, 4, usb.Full)
	if c != usb.OK {
		t.Fatal(c)
	}
	if reused == first {
		t.Fatal("attachment generation reused")
	}
	if c = state.ValidateEndpoint(current); c != usb.Stale {
		t.Fatal(c)
	}
	if _, _, _, c = state.Snapshot(other); c != usb.OK {
		t.Fatal(c)
	}
	if c = state.ObserveConfiguration(first, 7); c != usb.Stale {
		t.Fatal(c)
	}
}

func TestSameConfigurationReinitializesAuthority(t *testing.T) {
	var state State
	var a [1]AttachmentRecord
	var i [1]InterfaceRecord
	var e [1]EndpointRecord
	if c := state.Init(a[:], i[:], e[:]); c != usb.OK {
		t.Fatal(c)
	}
	id, _ := state.Attach(0, 1, usb.Full)
	view := testView(t)
	if _, c := state.ObserveClaim(id, view, 0, 0); c != usb.InvalidState {
		t.Fatal(c)
	}
	if c := state.ObserveConfiguration(id, 7); c != usb.OK {
		t.Fatal(c)
	}
	claim, _ := state.ObserveClaim(id, view, 0, 0)
	endpoint, _ := state.Bind(claim, view, 0x81)
	if c := state.ObserveConfiguration(id, 7); c != usb.OK {
		t.Fatal(c)
	}
	if c := state.ValidateEndpoint(endpoint); c != usb.Stale {
		t.Fatal(c)
	}
	if c := state.ReleaseClaim(claim); c != usb.Stale {
		t.Fatal(c)
	}
	if c := state.Init(a[:], i[:], e[:]); c != usb.Busy {
		t.Fatal(c)
	}
}
