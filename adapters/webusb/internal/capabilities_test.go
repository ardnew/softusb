package internal

import (
	"testing"

	"github.com/ardnew/softusb/host"
)

func TestPowerSupportCapabilities(t *testing.T) {
	if got := PowerSupport(); got != (host.PowerCapabilities{}) {
		t.Fatalf("PowerSupport() = %+v, want zero capabilities", got)
	}
}

func TestPeriodicSupportCapabilities(t *testing.T) {
	want := host.PeriodicCapabilities{
		Interrupt:      true,
		IsochronousIN:  true,
		IsochronousOUT: true,
		Scheduling:     host.IsoASAP,
	}
	if got := PeriodicSupport(); got != want {
		t.Fatalf("PeriodicSupport() = %+v, want %+v", got, want)
	}
}
