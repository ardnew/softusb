package bot

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestFailedHostRecoveryBlocksNewCBW(t *testing.T) {
	m := newModelLink(t, Plan{})
	m.tamperTag = true
	m.pipes.resetFailure = true
	var client Client
	mustCode(t, client.Init(m, 0), usb.OK)
	_, code := client.Execute(0, DataNone, []byte{0}, nil)
	mustCode(t, code, usb.IOFailure)
	_, code = client.Execute(0, DataNone, []byte{0}, nil)
	mustCode(t, code, usb.InvalidState)
	mustCode(t, client.Init(m, 0), usb.Busy)
	if m.commands.finish != 1 {
		t.Fatal("command entered incomplete recovery", m.commands.finish)
	}
	m.pipes.resetFailure = false
	m.tamperTag = false
	mustCode(t, client.Recover(), usb.OK)
	result, code := client.Execute(0, DataNone, []byte{0}, nil)
	mustCode(t, code, usb.OK)
	if result.Status != Passed || m.commands.finish != 2 {
		t.Fatal(result, m.commands.finish)
	}
}
