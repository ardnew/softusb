package device

import "github.com/ardnew/softusb/usb"

const (
	reqGetStatus        = 0
	reqClearFeature     = 1
	reqSetFeature       = 3
	reqSetAddress       = 5
	reqGetDescriptor    = 6
	reqSetDescriptor    = 7
	reqGetConfiguration = 8
	reqSetConfiguration = 9
	reqGetInterface     = 10
	reqSetInterface     = 11
	reqSynchFrame       = 12
)

const (
	recipientDevice    = 0
	recipientInterface = 1
	recipientEndpoint  = 2
)

func (e *Engine) dispatch(s usb.Setup, now uint64) usb.Code {
	typ := (s.RequestType >> 5) & 3
	recipient := s.RequestType & 31
	if typ == 0 {
		return e.standard(s, recipient, s.RequestType&0x80 != 0, now)
	}
	if (typ != 1 && typ != 2) || recipient > recipientEndpoint {
		return usb.Stall
	}
	reply, code := e.handler.Control(s, e.mem.Reply)
	if code != usb.OK {
		return code
	}
	if s.Length == 0 {
		if reply.Kind != NoData {
			return usb.Stall
		}
		e.snap.Stage = StatusStageIN
		e.startDeadline(now, deadlineStatus, 50000)
		return usb.OK
	}
	if s.RequestType&0x80 != 0 {
		if reply.Kind != DataIN {
			return usb.Stall
		}
		e.response = reply.Data
		e.beginIN(now)
		return usb.OK
	}
	if reply.Kind != DataOUT || int(s.Length) > len(e.mem.OUT) {
		return usb.Stall
	}
	e.packetSize = e.mps()
	e.snap.Stage = DataStageOUT
	e.startDeadline(now, deadlineOUT, e.outBudget)
	return usb.OK
}

func (e *Engine) standard(
	s usb.Setup,
	rec uint8,
	in bool,
	now uint64,
) usb.Code {
	if s.RequestType&0x60 != 0 {
		return usb.Stall
	}
	switch s.Request {
	case reqGetStatus:
		if !in || s.Value != 0 || s.Length != 2 {
			return usb.Stall
		}
		var bits uint16
		switch rec {
		case recipientDevice:
			if s.Index != 0 {
				return usb.Stall
			}
			if len(e.image.Configurations) > 0 {
				v, c := e.image.Configuration(uint8(e.configIndex()), false)
				if c == usb.OK && v.Descriptor().Attributes&0x40 != 0 {
					bits |= 1
				}
			}
			if e.remoteWake {
				bits |= 2
			}
		case recipientInterface:
			if e.snap.Configuration == 0 || s.Index > 255 ||
				!e.activeInterface(uint8(s.Index)) {
				return usb.Stall
			}
		case recipientEndpoint:
			a := usb.EndpointAddress(uint8(s.Index))
			if s.Index > 255 || !a.Valid() || !e.activeEndpoint(a) && a != 0 {
				return usb.Stall
			}
			h, c := e.hw.Halted(a)
			if c != usb.OK {
				return c
			}
			if h {
				bits = 1
			}
		default:
			return usb.Stall
		}
		e.mem.Reply[0] = byte(bits)
		e.mem.Reply[1] = byte(bits >> 8)
		e.response = e.mem.Reply[:2]
		e.beginIN(now)
		return usb.OK
	case reqGetDescriptor:
		if !in || rec > recipientInterface {
			return usb.Stall
		}
		return e.getDescriptor(s, rec, now)
	case reqSetDescriptor:
		return usb.Stall
	case reqGetConfiguration:
		if !in || rec != recipientDevice || s.Value != 0 || s.Index != 0 ||
			s.Length != 1 ||
			e.snap.Address == 0 {
			return usb.Stall
		}
		e.mem.Reply[0] = e.snap.Configuration
		e.response = e.mem.Reply[:1]
		e.beginIN(now)
		return usb.OK
	case reqSetAddress:
		if rec != recipientDevice || s.Index != 0 || s.Length != 0 ||
			s.Value > 127 ||
			e.snap.Configuration != 0 {
			return usb.Stall
		}
		e.action = 1
		e.actionValue = uint8(s.Value)
		e.snap.Stage = StatusStageIN
		e.startDeadline(now, deadlineStatus, 50000)
		return usb.OK
	case reqSetConfiguration:
		if rec != recipientDevice || s.Index != 0 || s.Length != 0 ||
			s.Value > 255 ||
			e.snap.Address == 0 {
			return usb.Stall
		}
		if c := e.installConfiguration(uint8(s.Value)); c != usb.OK {
			return c
		}
		e.remoteWake = false
		e.snap.RemoteWakeup = false
		e.snap.Stage = StatusStageIN
		e.startDeadline(now, deadlineStatus, 50000)
		return usb.OK
	case reqGetInterface:
		if !in || rec != recipientInterface || s.Value != 0 || s.Length != 1 ||
			s.Index > 255 ||
			e.snap.Configuration == 0 {
			return usb.Stall
		}
		for _, x := range e.mem.Interfaces[:e.interfaceCount] {
			if x.Number == uint8(s.Index) {
				e.mem.Reply[0] = x.Alternate
				e.response = e.mem.Reply[:1]
				e.beginIN(now)
				return usb.OK
			}
		}
		return usb.Stall
	case reqSetInterface:
		if rec != recipientInterface || s.Length != 0 || s.Index > 255 ||
			s.Value > 255 ||
			e.snap.Configuration == 0 {
			return usb.Stall
		}
		if c := e.installInterface(
			uint8(s.Index),
			uint8(s.Value),
		); c != usb.OK {
			return c
		}
		e.snap.Stage = StatusStageIN
		e.startDeadline(now, deadlineStatus, 50000)
		return usb.OK
	case reqClearFeature, reqSetFeature:
		return e.feature(s, rec, in, now)
	case reqSynchFrame:
		if !in || rec != recipientEndpoint || s.Value != 0 || s.Length != 2 ||
			s.Index > 255 {
			return usb.Stall
		}
		a := usb.EndpointAddress(uint8(s.Index))
		if !a.Valid() || !e.activeEndpoint(a) {
			return usb.Stall
		}
		d, ok := e.endpoint(a)
		if !ok || d.TransferType() != usb.Isochronous {
			return usb.Stall
		}
		f, c := e.hw.Frame(a)
		if c != usb.OK {
			return c
		}
		e.mem.Reply[0] = byte(f)
		e.mem.Reply[1] = byte(f >> 8)
		e.response = e.mem.Reply[:2]
		e.beginIN(now)
		return usb.OK
	default:
		return usb.Stall
	}
}

func (e *Engine) getDescriptor(s usb.Setup, rec uint8, now uint64) usb.Code {
	typ, index := uint8(s.Value>>8), uint8(s.Value)
	var b []byte
	switch typ {
	case usb.DescriptorDevice:
		if rec != recipientDevice || index != 0 || s.Index != 0 {
			return usb.Stall
		}
		b = e.image.Device
	case usb.DescriptorConfiguration, usb.DescriptorOtherSpeedConfiguration:
		if rec != recipientDevice || s.Index != 0 {
			return usb.Stall
		}
		v, c := e.image.Configuration(
			index,
			typ == usb.DescriptorOtherSpeedConfiguration,
		)
		if c != usb.OK {
			return c
		}
		b = v.Raw()
	case usb.DescriptorString:
		if rec != recipientDevice || index == 0 && s.Index != 0 {
			return usb.Stall
		}
		var c usb.Code
		b, c = e.image.String(index, s.Index)
		if c != usb.OK {
			return c
		}
	case usb.DescriptorDeviceQualifier:
		if rec != recipientDevice || index != 0 || s.Index != 0 ||
			e.image.Speed == usb.Low ||
			len(e.image.Qualifier) == 0 {
			return usb.Stall
		}
		b = e.image.Qualifier
	case usb.DescriptorBOS:
		if rec != recipientDevice || index != 0 || s.Index != 0 ||
			len(e.image.BOS) == 0 {
			return usb.Stall
		}
		b = e.image.BOS
	default:
		if rec == recipientInterface &&
			(typ == usb.DescriptorInterface || typ == 0x21 || typ == 0x22) &&
			s.Index <= 255 {
			r, code := e.handler.Control(s, e.mem.Reply)
			if code != usb.OK {
				return code
			}
			if r.Kind != DataIN {
				return usb.Stall
			}
			b = r.Data
		} else {
			return usb.Stall
		}
	}
	if len(b) == 0 {
		return usb.Stall
	}
	e.response = b
	e.beginIN(now)
	return usb.OK
}

func (e *Engine) feature(s usb.Setup, rec uint8, in bool, now uint64) usb.Code {
	if s.Length != 0 {
		return usb.Stall
	}
	set := s.Request == reqSetFeature
	switch rec {
	case recipientDevice:
		if set && s.Value == 2 && uint8(s.Index) == 0 &&
			e.image.Speed == usb.High {
			selector := uint8(s.Index >> 8)
			if selector >= 1 && selector <= 5 &&
				e.hw.TestModeSupported(selector) {
				e.action = 2
				e.actionTest = selector
				e.snap.Stage = StatusStageIN
				e.startDeadline(now, deadlineStatus, 50000)
				return usb.OK
			}
			return usb.Stall
		}
		if s.Index != 0 || s.Value != 1 || e.snap.Configuration == 0 {
			return usb.Stall
		}
		v, c := e.image.Configuration(uint8(e.configIndex()), false)
		if c != usb.OK || v.Descriptor().Attributes&0x20 == 0 {
			return usb.Stall
		}
		e.remoteWake = set
		e.snap.RemoteWakeup = set
	case recipientEndpoint:
		a := usb.EndpointAddress(uint8(s.Index))
		if s.Index > 255 || !a.Valid() || a.Number() == 0 || s.Value != 0 ||
			!e.activeEndpoint(a) {
			return usb.Stall
		}
		if c := e.hw.SetHalt(a, set); c != usb.OK {
			return c
		}
	default:
		return usb.Stall
	}
	e.snap.Stage = StatusStageIN
	e.startDeadline(now, deadlineStatus, 50000)
	return usb.OK
}

func (e *Engine) beginIN(now uint64) {
	if e.setup.Length == 0 {
		e.snap.Stage = StatusStageIN
		e.startDeadline(now, deadlineStatus, 50000)
		return
	}
	e.offset = 0
	e.packetSize = e.mps()
	if len(e.response) > int(e.setup.Length) {
		e.response = e.response[:int(e.setup.Length)]
	}
	e.needZLP = len(e.response) > 0 && len(e.response) < int(e.setup.Length) &&
		len(e.response)%e.packetSize == 0
	e.snap.Stage = DataStageIN
	e.startDeadline(now, deadlineIN, 500000)
}

func (e *Engine) configIndex() int {
	for i, b := range e.image.Configurations {
		v, c := usb.ParseConfig(b, e.image.Speed)
		if c == usb.OK && v.Value() == e.snap.Configuration {
			return i
		}
	}
	return -1
}

func (e *Engine) activeInterface(n uint8) bool {
	for _, x := range e.mem.Interfaces[:e.interfaceCount] {
		if x.Number == n {
			return true
		}
	}
	return false
}

func (e *Engine) activeEndpoint(a usb.EndpointAddress) bool {
	if a.Number() == 0 {
		return true
	}
	for _, x := range e.mem.Endpoints[:e.endpointCount] {
		if x.Descriptor.Address == a {
			return true
		}
	}
	return false
}

func (e *Engine) endpoint(
	a usb.EndpointAddress,
) (usb.EndpointDescriptor, bool) {
	for _, x := range e.mem.Endpoints[:e.endpointCount] {
		if x.Descriptor.Address == a {
			return x.Descriptor, true
		}
	}
	return usb.EndpointDescriptor{}, false
}

func (e *Engine) installConfiguration(value uint8) usb.Code {
	n := 0
	var view usb.ConfigView
	if value != 0 {
		found := false
		for _, raw := range e.image.Configurations {
			v, c := usb.ParseConfig(raw, e.image.Speed)
			if c == usb.OK && v.Value() == value {
				view = v
				found = true
				break
			}
		}
		if !found {
			return usb.Stall
		}
		n = int(view.Interfaces())
	}
	if n > len(e.mem.ProposedInterfaces) {
		return usb.Exhausted
	}
	clear(e.mem.ProposedInterfaces)
	clear(e.mem.ProposedEndpoints)
	ec, ic := 0, 0
	if value != 0 {
		for i := uint16(0); i < 256; i++ {
			d, ok := view.InterfaceAt(i)
			if !ok {
				break
			}
			if d.Alternate != 0 {
				continue
			}
			e.mem.ProposedInterfaces[ic] = InterfaceSetting{
				Number:    d.Number,
				Alternate: 0,
			}
			ic++
			for j := uint8(0); j < d.NumEndpoints; j++ {
				ep, ok := view.Endpoint(d.Number, 0, j)
				if !ok || ec >= len(e.mem.ProposedEndpoints) {
					return usb.Exhausted
				}
				e.mem.ProposedEndpoints[ec] = Endpoint{
					Interface:  d.Number,
					Descriptor: ep,
				}
				ec++
			}
		}
	}
	if c := e.hw.Prepare(
		Activation{
			Configuration: value,
			Endpoints:     e.mem.ProposedEndpoints[:ec],
			Scope:         SelectConfiguration,
		},
	); c != usb.OK {
		return c
	}
	if c := e.hw.Commit(); c != usb.OK {
		if e.hw.Rollback() != usb.OK {
			e.snap.Stage = Faulted
			return usb.AdapterFault
		}
		return c
	}
	e.mem.Interfaces, e.mem.ProposedInterfaces = e.mem.ProposedInterfaces, e.mem.Interfaces
	e.mem.Endpoints, e.mem.ProposedEndpoints = e.mem.ProposedEndpoints, e.mem.Endpoints
	e.interfaceCount, e.endpointCount = ic, ec
	e.snap.Configuration = value
	return usb.OK
}

func (e *Engine) installInterface(number, alternate uint8) usb.Code {
	idx := e.configIndex()
	if idx < 0 {
		return usb.Stall
	}
	view, c := e.image.Configuration(uint8(idx), false)
	if c != usb.OK {
		return c
	}
	if _, ok := view.Interface(number, alternate); !ok {
		return usb.Stall
	}
	copy(
		e.mem.ProposedInterfaces[:e.interfaceCount],
		e.mem.Interfaces[:e.interfaceCount],
	)
	clear(e.mem.ProposedEndpoints)
	n := -1
	for i, x := range e.mem.ProposedInterfaces[:e.interfaceCount] {
		if x.Number == number {
			n = i
			break
		}
	}
	if n < 0 {
		return usb.Stall
	}
	e.mem.ProposedInterfaces[n].Alternate = alternate
	ec := 0
	for _, setting := range e.mem.ProposedInterfaces[:e.interfaceCount] {
		for j := uint8(0); j < view.EndpointCount(setting.Number, setting.Alternate); j++ {
			ep, ok := view.Endpoint(setting.Number, setting.Alternate, j)
			if !ok || ec >= len(e.mem.ProposedEndpoints) {
				return usb.Exhausted
			}
			e.mem.ProposedEndpoints[ec] = Endpoint{
				Interface:  setting.Number,
				Descriptor: ep,
			}
			ec++
		}
	}
	if c := e.hw.Prepare(
		Activation{
			Configuration: e.snap.Configuration,
			Endpoints:     e.mem.ProposedEndpoints[:ec],
			Scope:         SelectInterface,
			Interface:     number,
		},
	); c != usb.OK {
		return c
	}
	if c := e.hw.Commit(); c != usb.OK {
		if e.hw.Rollback() != usb.OK {
			e.snap.Stage = Faulted
			return usb.AdapterFault
		}
		return c
	}
	e.mem.Interfaces, e.mem.ProposedInterfaces = e.mem.ProposedInterfaces, e.mem.Interfaces
	e.mem.Endpoints, e.mem.ProposedEndpoints = e.mem.ProposedEndpoints, e.mem.Endpoints
	e.endpointCount = ec
	return usb.OK
}
