// Package host owns portable, generation-bound attachment and interface state.
// State methods report observed native state; they never issue USB requests,
// claim an OS interface, detach a driver, or assign an address on an OS host.
package host

import "github.com/ardnew/softusb/usb"

type AttachmentRecord struct {
	id            usb.AttachmentID
	address       uint8
	speed         usb.Speed
	configuration uint8
	live          bool
}
type InterfaceRecord struct {
	attachment        usb.AttachmentID
	generation        uint64
	number, alternate uint8
	live              bool
}
type EndpointRecord struct {
	id         usb.EndpointID
	claim      Claim
	descriptor usb.EndpointDescriptor
	live       bool
}

// Claim denotes an explicitly acquired native interface, not just a descriptor.
type Claim struct {
	Attachment usb.AttachmentID
	Slot       uint32
	Generation uint64
}

// State has one logical owner. Supplied record arrays are exclusively borrowed
// until all attachments have been detached. Accepted transfers are owned by a
// separate usb.Pool and must still retire after state invalidation.
type State struct {
	attachments []AttachmentRecord
	interfaces  []InterfaceRecord
	endpoints   []EndpointRecord
	serial      uint64
	initialized bool
}

func (s *State) Init(
	a []AttachmentRecord,
	i []InterfaceRecord,
	e []EndpointRecord,
) usb.Code {
	if s.initialized {
		for n := range s.attachments {
			if s.attachments[n].live {
				return usb.Busy
			}
		}
	}
	if len(a) == 0 || len(a) > 65536 {
		return usb.Malformed
	}
	for n := range a {
		a[n] = AttachmentRecord{}
	}
	for n := range i {
		i[n] = InterfaceRecord{}
	}
	for n := range e {
		e[n] = EndpointRecord{}
	}
	s.attachments, s.interfaces, s.endpoints = a, i, e
	s.initialized = true
	return usb.OK
}

func (s *State) next() (uint64, usb.Code) {
	if s.serial == ^uint64(0) {
		return 0, usb.Exhausted
	}
	s.serial++
	return s.serial, usb.OK
}

// Attach registers an independently observed addressed attachment. Addresses
// belong to domains; the same address in a different domain is not a collision.
func (s *State) Attach(
	domain uint16,
	address uint8,
	speed usb.Speed,
) (usb.AttachmentID, usb.Code) {
	if !s.initialized {
		return usb.AttachmentID{}, usb.InvalidState
	}
	if address == 0 || address > 127 || speed < usb.Low || speed > usb.High {
		return usb.AttachmentID{}, usb.Malformed
	}
	free := -1
	for n := range s.attachments {
		a := &s.attachments[n]
		if a.live && a.id.Domain == domain && a.address == address {
			return usb.AttachmentID{}, usb.Busy
		}
		if !a.live && free < 0 {
			free = n
		}
	}
	if free < 0 {
		return usb.AttachmentID{}, usb.Exhausted
	}
	g, c := s.next()
	if c != usb.OK {
		return usb.AttachmentID{}, c
	}
	id := usb.AttachmentID{Domain: domain, Slot: uint16(free), Generation: g}
	s.attachments[free] = AttachmentRecord{
		id:      id,
		address: address,
		speed:   speed,
		live:    true,
	}
	return id, usb.OK
}

func (s *State) attachment(id usb.AttachmentID) (*AttachmentRecord, usb.Code) {
	if !s.initialized || int(id.Slot) >= len(s.attachments) {
		return nil, usb.Stale
	}
	a := &s.attachments[id.Slot]
	if !a.live || a.id != id {
		return nil, usb.Stale
	}
	return a, usb.OK
}

func (s *State) Snapshot(
	id usb.AttachmentID,
) (address uint8, speed usb.Speed, configuration uint8, code usb.Code) {
	a, c := s.attachment(id)
	if c != usb.OK {
		return 0, 0, 0, c
	}
	return a.address, a.speed, a.configuration, usb.OK
}

func (s *State) invalidate(id usb.AttachmentID) {
	for n := range s.endpoints {
		if s.endpoints[n].live && s.endpoints[n].id.Attachment == id {
			s.endpoints[n].live = false
		}
	}
	for n := range s.interfaces {
		if s.interfaces[n].live && s.interfaces[n].attachment == id {
			s.interfaces[n].live = false
		}
	}
}

// ObserveConfiguration installs authoritative active state after native
// success.
// Even selecting the same value reinitializes endpoint/interface generations.
func (s *State) ObserveConfiguration(
	id usb.AttachmentID,
	value uint8,
) usb.Code {
	a, c := s.attachment(id)
	if c != usb.OK {
		return c
	}
	s.invalidate(id)
	a.configuration = value
	return usb.OK
}

func (s *State) Detach(id usb.AttachmentID) usb.Code {
	a, c := s.attachment(id)
	if c != usb.OK {
		return c
	}
	s.invalidate(id)
	a.live = false
	return usb.OK
}

// ObserveClaim records explicit native authority and an observed alternate.
// The borrowed configuration image must be kept immutable while being used.
func (s *State) ObserveClaim(
	id usb.AttachmentID,
	image usb.ConfigView,
	number, alternate uint8,
) (Claim, usb.Code) {
	a, c := s.attachment(id)
	if c != usb.OK {
		return Claim{}, c
	}
	if a.configuration == 0 || image.Value() != a.configuration ||
		image.Speed() != a.speed ||
		image.DescriptorType() != usb.DescriptorConfiguration {
		return Claim{}, usb.InvalidState
	}
	if _, ok := image.Interface(number, alternate); !ok {
		return Claim{}, usb.Malformed
	}
	free := -1
	for n := range s.interfaces {
		i := &s.interfaces[n]
		if i.live && i.attachment == id && i.number == number {
			return Claim{}, usb.Busy
		}
		if !i.live && free < 0 {
			free = n
		}
	}
	if free < 0 {
		return Claim{}, usb.Exhausted
	}
	g, c := s.next()
	if c != usb.OK {
		return Claim{}, c
	}
	s.interfaces[free] = InterfaceRecord{
		attachment: id,
		generation: g,
		number:     number,
		alternate:  alternate,
		live:       true,
	}
	return Claim{Attachment: id, Slot: uint32(free), Generation: g}, usb.OK
}

func (s *State) claim(claim Claim) (*InterfaceRecord, usb.Code) {
	if _, c := s.attachment(claim.Attachment); c != usb.OK {
		return nil, c
	}
	if uint64(claim.Slot) >= uint64(len(s.interfaces)) {
		return nil, usb.Stale
	}
	i := &s.interfaces[claim.Slot]
	if !i.live || i.attachment != claim.Attachment ||
		i.generation != claim.Generation {
		return nil, usb.Stale
	}
	return i, usb.OK
}

func (s *State) invalidateClaim(claim Claim) {
	for n := range s.endpoints {
		if s.endpoints[n].live && s.endpoints[n].claim == claim {
			s.endpoints[n].live = false
		}
	}
}

func (s *State) ReleaseClaim(claim Claim) usb.Code {
	i, c := s.claim(claim)
	if c != usb.OK {
		return c
	}
	s.invalidateClaim(claim)
	i.live = false
	return usb.OK
}

// ObserveAlternate invalidates only this interface, not unrelated functions.
func (s *State) ObserveAlternate(
	claim Claim,
	image usb.ConfigView,
	alternate uint8,
) (Claim, usb.Code) {
	i, c := s.claim(claim)
	if c != usb.OK {
		return Claim{}, c
	}
	a, _ := s.attachment(claim.Attachment)
	if image.Value() != a.configuration || image.Speed() != a.speed ||
		image.DescriptorType() != usb.DescriptorConfiguration {
		return Claim{}, usb.InvalidState
	}
	if _, ok := image.Interface(i.number, alternate); !ok {
		return Claim{}, usb.Malformed
	}
	g, c := s.next()
	if c != usb.OK {
		return Claim{}, c
	}
	s.invalidateClaim(claim)
	i.alternate = alternate
	i.generation = g
	claim.Generation = g
	return claim, usb.OK
}

// Bind maps a descriptor in the claimed active alternate to a fresh endpoint.
// Native adapters must admit capabilities and obtain the mapping before Bind.
func (s *State) Bind(
	claim Claim,
	image usb.ConfigView,
	address usb.EndpointAddress,
) (usb.EndpointID, usb.Code) {
	i, c := s.claim(claim)
	if c != usb.OK {
		return usb.EndpointID{}, c
	}
	a, _ := s.attachment(claim.Attachment)
	if image.Value() != a.configuration || image.Speed() != a.speed ||
		image.DescriptorType() != usb.DescriptorConfiguration {
		return usb.EndpointID{}, usb.InvalidState
	}
	if !address.Valid() || address.Number() == 0 {
		return usb.EndpointID{}, usb.Malformed
	}
	var d usb.EndpointDescriptor
	found := false
	for n := range image.EndpointCount(i.number, i.alternate) {
		ep, ok := image.Endpoint(i.number, i.alternate, n)
		if ok && ep.Address == address {
			d = ep
			found = true
			break
		}
	}
	if !found {
		return usb.EndpointID{}, usb.Malformed
	}
	free := -1
	for n := range s.endpoints {
		e := &s.endpoints[n]
		if e.live && e.id.Attachment == claim.Attachment &&
			e.id.Address == address {
			return usb.EndpointID{}, usb.Busy
		}
		if !e.live && free < 0 {
			free = n
		}
	}
	if free < 0 {
		return usb.EndpointID{}, usb.Exhausted
	}
	g, c := s.next()
	if c != usb.OK {
		return usb.EndpointID{}, c
	}
	id := usb.EndpointID{
		Attachment: claim.Attachment,
		Epoch:      g,
		Address:    address,
	}
	s.endpoints[free] = EndpointRecord{
		id:         id,
		claim:      claim,
		descriptor: d,
		live:       true,
	}
	return id, usb.OK
}

// EndpointDescriptor returns metadata only for a currently authoritative
// handle.
func (s *State) EndpointDescriptor(
	id usb.EndpointID,
) (usb.EndpointDescriptor, usb.Code) {
	if _, c := s.attachment(id.Attachment); c != usb.OK {
		return usb.EndpointDescriptor{}, c
	}
	for n := range s.endpoints {
		e := &s.endpoints[n]
		if e.live && e.id == id {
			_, c := s.claim(e.claim)
			return e.descriptor, c
		}
	}
	return usb.EndpointDescriptor{}, usb.Stale
}

func (s *State) ValidateEndpoint(id usb.EndpointID) usb.Code {
	_, c := s.EndpointDescriptor(id)
	return c
}
