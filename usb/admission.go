package usb

// Mode describes who owns enumeration and endpoint-zero protocol execution.
type Mode uint8

const (
	HostController Mode = iota + 1
	ManagedHost
	DeviceController
	ManagedFunction
)

type CancellationScope uint8

const (
	CancelRequest CancellationScope = iota + 1
	CancelPipe
	CancelInterface
	CancelSession
)

type ConfigurationPolicy uint8

const (
	AnyConfiguration ConfigurationPolicy = iota + 1
	FirstConfiguration
	ObservedConfiguration
)

type ControlCommit uint8

const (
	DelayNoDataStatus ControlCommit = 1 << iota
	RejectOUTBeforeStatus
)

// Capabilities describe native expressiveness, not current claims or
// permission.
// All bounds are explicit: zero capacity supports no such resources.
//
// Masks use 1<<Speed and 1<<[TransferType].
// [Admission] never activates a native endpoint.
type Capabilities struct {
	Mode              Mode
	Speeds            uint8
	Transfers         uint8
	Configurations    ConfigurationPolicy
	AlternateSettings bool
	MaxInterfaces     uint16
	MaxIN, MaxOUT     uint16
	MaxEndpointNumber uint8
	Control           ControlCommit
	Cancel            CancellationScope
}

// Admission supplies the requested mode/policy and the current native facts.
// Index is an enumeration index, never bConfigurationValue. ObservedValue must
// be refreshed after reconfiguration; it is not a capability bit.
type Admission struct {
	Mode          Mode
	Speed         Speed
	Index         uint8
	ObservedValue uint8
	Control       ControlCommit
	// Isolation requires cancellation no coarser than this scope; zero imposes
	// none.
	Isolation CancellationScope
}

// AdmitConfig first checks canonical generated wire/topology validity, then
// backend restrictions. It computes maximal simultaneous directional endpoint
// use across independently selectable alternates, without hidden allocation.
func AdmitConfig(data []byte, caps Capabilities, need Admission) Code {
	if c := ValidateGeneratedConfig(data, need.Speed); c != OK {
		return c
	}
	v, c := ParseConfig(data, need.Speed)
	if c != OK {
		return c
	}
	return AdmitView(v, caps, need)
}

// AdmitView admits a structurally validated host view without imposing the
// generator's unknown-extension policy. The view must remain immutable.
func AdmitView(v ConfigView, caps Capabilities, need Admission) Code {
	if need.Mode < HostController || need.Mode > ManagedFunction ||
		need.Speed < Low ||
		need.Speed > High {
		return Malformed
	}
	if caps.Mode != need.Mode || caps.Speeds&(1<<need.Speed) == 0 ||
		need.Control&^caps.Control != 0 {
		return Unsupported
	}
	if caps.Cancel < CancelRequest || caps.Cancel > CancelSession {
		return Malformed
	}
	if need.Isolation > CancelSession {
		return Malformed
	}
	if need.Isolation != 0 && caps.Cancel > need.Isolation {
		return Unsupported
	}
	switch caps.Configurations {
	case AnyConfiguration:
	case FirstConfiguration:
		if need.Index != 0 {
			return Unsupported
		}
	case ObservedConfiguration:
		if need.ObservedValue == 0 || v.Value() != need.ObservedValue {
			return InvalidState
		}
	default:
		return Unsupported
	}
	if len(v.Raw()) == 0 || v.speed != need.Speed {
		return InvalidState
	}
	if uint16(v.Interfaces()) > caps.MaxInterfaces {
		return Unsupported
	}
	var maxIN, maxOUT [256]uint8
	var number, in, out uint8
	it := NewDescriptorIter(v.Raw())
	for {
		d, ok, c := it.Next()
		if c != OK {
			return c
		}
		if !ok {
			break
		}
		switch d.Type {
		case DescriptorInterface:
			if in > maxIN[number] {
				maxIN[number] = in
			}
			if out > maxOUT[number] {
				maxOUT[number] = out
			}
			in, out = 0, 0
			number = d.Raw[2]
			if d.Raw[3] != 0 && !caps.AlternateSettings {
				return Unsupported
			}
		case DescriptorEndpoint:
			ep := EndpointDescriptor{
				Address:       EndpointAddress(d.Raw[2]),
				Attributes:    d.Raw[3],
				MaxPacketSize: get16(d.Raw[4:6]),
				Interval:      d.Raw[6],
			}
			if ep.Address.Number() > caps.MaxEndpointNumber ||
				caps.Transfers&(1<<ep.TransferType()) == 0 {
				return Unsupported
			}
			if ep.Address.Direction() == In {
				in++
			} else {
				out++
			}
		}
	}
	if in > maxIN[number] {
		maxIN[number] = in
	}
	if out > maxOUT[number] {
		maxOUT[number] = out
	}
	var totalIN, totalOUT uint16
	for n := range maxIN {
		totalIN += uint16(maxIN[n])
		totalOUT += uint16(maxOUT[n])
	}
	if totalIN > caps.MaxIN || totalOUT > caps.MaxOUT {
		return Unsupported
	}
	return OK
}
