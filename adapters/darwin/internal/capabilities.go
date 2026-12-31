package internal

import "github.com/ardnew/softusb/host"

// PowerSupport reflects IOUSBHostInterface.idleTimeout and
// setIdleTimeout:error:. The timeout changes the delay before device suspend
// after interface pipes go idle; IOUSBHost exposes no wake configuration or
// resume-wait operation here.
func PowerSupport() host.PowerCapabilities {
	return host.PowerCapabilities{
		IdleScope: host.IdleInterfacePolicy,
		IdleDelay: true,
	}
}

// PeriodicSupport reports the native operations this adapter can use. A zero
// firstFrameNumber means "next available" only on XHCI, so it is not advertised
// as a controller-independent ASAP mode.
func PeriodicSupport() host.PeriodicCapabilities {
	return host.PeriodicCapabilities{
		Interrupt:      true,
		IsochronousIN:  true,
		IsochronousOUT: true,
		Scheduling:     host.IsoExplicitFrame,
	}
}
