package host

// IdleScope identifies what an idle-policy operation can change. It does not
// promise that the operating system will physically suspend a device.
type IdleScope uint8

const (
	IdleUnsupported IdleScope = iota
	IdleFileVote
	IdleInterfacePolicy
	IdleDevicePolicy
)

// PowerCapabilities describes native operations, not USB descriptor promises.
// RemoteWakeup means an exposed native wake configuration operation exists;
// no backend may infer it just from the device's remote-wakeup attribute.
type PowerCapabilities struct {
	IdleScope     IdleScope
	IdleDelay     bool
	WaitForResume bool
	RemoteWakeup  bool
}

// IsoScheduling identifies admitted native scheduling modes.
type IsoScheduling uint8

const (
	IsoASAP IsoScheduling = 1 << iota
	IsoExplicitFrame
)

// PeriodicCapabilities describes implemented native entry points. Endpoint
// geometry, speed, frame, and native-capacity admission still apply per
// request.
// ContinueStream refers to a native continuity check, not a gaplessness claim.
type PeriodicCapabilities struct {
	Interrupt      bool
	IsochronousIN  bool
	IsochronousOUT bool
	Scheduling     IsoScheduling
	ContinueStream bool
}
