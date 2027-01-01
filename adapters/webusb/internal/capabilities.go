package internal

import "github.com/ardnew/softusb/host"

func PowerSupport() host.PowerCapabilities { return host.PowerCapabilities{} }

func PeriodicSupport() host.PeriodicCapabilities {
	return host.PeriodicCapabilities{
		Interrupt:      true,
		IsochronousIN:  true,
		IsochronousOUT: true,
		Scheduling:     host.IsoASAP,
	}
}
