package usb

import "unsafe"

// AttachmentID names one attachment generation within a bus domain. Domain
// and Slot are parent-runtime identities; Generation must be nonzero.
type AttachmentID struct {
	Domain     uint16
	Slot       uint16
	Generation uint64
}

// Valid reports whether the attachment generation can identify a live object.
func (id AttachmentID) Valid() bool { return id.Generation != 0 }

// EndpointID binds an endpoint address to one attachment and endpoint epoch.
// Parent runtimes advance Epoch whenever endpoint configuration changes.
type EndpointID struct {
	Attachment AttachmentID
	Epoch      uint64
	Address    EndpointAddress
}

// Valid reports whether all generation-bound identity fields are usable.
func (id EndpointID) Valid() bool {
	return id.Attachment.Valid() && id.Epoch != 0 && id.Address.Valid()
}

// Token identifies one reservation generation in a Pool slot. A token from an
// earlier use of the same slot is never valid for the current request.
type Token struct {
	Slot       uint32
	Generation uint64
}

// PacketResult is one isochronous packet outcome. Bytes may be nonzero when
// Status reports an error; Cause preserves the signed native cause code.
type PacketResult struct {
	Bytes  int
	Status Code
	Cause  int64
}

// Result is the native transfer outcome. Bytes reports partial progress even
// on error; Cause preserves the signed native cause code (zero when absent).
// Pool.Record copies Packets into its reserved storage. Peek returns that
// storage as a read-only view until Take or Release.
type Result struct {
	Bytes   int
	Status  Code
	Cause   int64
	Packets []PacketResult
}

// Completion is the terminal handback visible to a consumer. Buffer and
// Result.Packets returned by Peek remain leased/read-only until Take or
// Release; Take returns packet results copied into caller storage.
type Completion struct {
	Token         Token
	Endpoint      EndpointID
	Buffer        []byte
	Result        Result
	StopRequested bool
}

// RequestSlot is one opaque caller-owned request reservation cell. Allocate a
// slice before Pool.Init and do not modify it while the pool is active.
type RequestSlot struct {
	generation     uint64
	state          slotState
	endpoint       EndpointID
	buffer         []byte
	packetStart    int
	packetNext     int
	packetCount    int
	payloadBytes   uint32
	nativeUnits    uint32
	completionSlot int
	stopRequested  bool
	hasResult      bool
	retired        bool
	contradiction  bool
	result         Result
}

// CompletionRecord is one opaque caller-owned terminal-result reservation
// cell. One distinct record is reserved before every submission attempt.
type CompletionRecord struct {
	used       bool
	ready      bool
	slot       uint32
	generation uint64
	endpoint   EndpointID
	result     Result
	stop       bool
}

type slotState uint8

const (
	slotFree slotState = iota
	slotSubmitting
	slotAccepted
	slotQuarantined
	slotTerminal
)

// Pool is single-owner state, not concurrency-safe. Callback/worker/ISR code
// must marshal bounded records to the owner that calls Pool methods; the Pool
// intentionally takes no locks, so callbacks cannot deadlock submission.
// A Pool must not be copied after initialization. Its caller-owned request,
// completion, and packet backing arrays must not be mutated independently.
type Pool struct {
	noCopy         noCopy
	slots          []RequestSlot
	completions    []CompletionRecord
	packets        []PacketResult
	nativeQuota    uint32
	nativeInUse    uint32
	payloadQuota   uint32
	payloadInUse   uint32
	packetHead     int
	generationBase uint64
	accepting      bool
	faulted        bool
	initialized    bool
}

type noCopy struct{}

func (*noCopy) Lock()   {}
func (*noCopy) Unlock() {}

// Init binds bounded caller-owned storage to a zero-value Pool. Request slots,
// terminal records, packet entries, native units, and aggregate payload bytes
// are separate capacities. It returns Busy rather than replacing live state; a
// clean pool may be reinitialized, and all supplied cells are cleared.
func (p *Pool) Init(
	slots []RequestSlot,
	completionRecords []CompletionRecord,
	packetStorage []PacketResult,
	nativeQuota, payloadQuota uint32,
) Code {
	generationBase := p.generationBase
	if p.initialized {
		if p.nativeInUse != 0 || p.payloadInUse != 0 {
			return Busy
		}
		for i := range p.slots {
			slot := &p.slots[i]
			if slot.state != slotFree {
				return Busy
			}
			if slot.generation > generationBase {
				generationBase = slot.generation
			}
		}
		for i := range p.completions {
			if p.completions[i].used {
				return Busy
			}
		}
		if generationBase == ^uint64(0) {
			return Exhausted
		}
	}
	for i := range slots {
		slots[i] = RequestSlot{generation: generationBase}
	}
	for i := range completionRecords {
		completionRecords[i] = CompletionRecord{}
	}
	for i := range packetStorage {
		packetStorage[i] = PacketResult{}
	}
	p.slots = slots
	p.packetHead = -1
	p.completions = completionRecords
	p.packets = packetStorage
	p.nativeQuota = nativeQuota
	p.nativeInUse = 0
	p.payloadQuota = payloadQuota
	p.payloadInUse = 0
	p.accepting = true
	p.faulted = false
	p.initialized = true
	return OK
}

// Begin atomically reserves a request slot, one terminal record, packetCount
// packet entries, nativeUnits, and len(buffer) payload bytes before submission.
// The buffer is borrowed through Take or Release. Active buffer byte ranges may
// not overlap; intersecting slices, including same-backing subslices, are
// detected and rejected with Busy. The caller must not access or mutate the
// buffer until Take or Release hands it back.
func (p *Pool) Begin(
	endpoint EndpointID,
	buffer []byte,
	packetCount int,
	nativeUnits uint32,
) (Token, Code) {
	if !p.initialized {
		return Token{}, InvalidState
	}
	if p.faulted {
		return Token{}, AdapterFault
	}
	if !p.accepting {
		return Token{}, InvalidState
	}
	if !endpoint.Valid() {
		if !endpoint.Attachment.Valid() || endpoint.Epoch == 0 {
			return Token{}, Stale
		}
		return Token{}, Malformed
	}
	if packetCount < 0 {
		return Token{}, Malformed
	}
	if packetCount > len(p.packets) {
		return Token{}, Exhausted
	}
	payloadBytes := uint64(len(buffer))
	if payloadBytes > uint64(p.payloadQuota-p.payloadInUse) {
		return Token{}, Exhausted
	}
	if nativeUnits > p.nativeQuota-p.nativeInUse {
		return Token{}, Exhausted
	}
	if p.overlapsActive(buffer) {
		return Token{}, Busy
	}

	slotIndex := -1
	for i := range p.slots {
		if p.slots[i].state == slotFree && p.slots[i].generation != ^uint64(0) {
			slotIndex = i
			break
		}
	}
	if slotIndex < 0 || uint64(slotIndex) > uint64(^uint32(0)) {
		return Token{}, Exhausted
	}

	completionIndex := -1
	for i := range p.completions {
		if !p.completions[i].used {
			completionIndex = i
			break
		}
	}
	if completionIndex < 0 {
		return Token{}, Exhausted
	}

	packetStart, ok := p.packetRange(packetCount)
	if !ok {
		return Token{}, Exhausted
	}

	generation := p.slots[slotIndex].generation
	if p.generationBase > generation {
		generation = p.generationBase
	}
	generation++
	token := Token{Slot: uint32(slotIndex), Generation: generation}
	slot := &p.slots[slotIndex]
	*slot = RequestSlot{
		generation:     generation,
		state:          slotSubmitting,
		endpoint:       endpoint,
		buffer:         buffer,
		packetStart:    packetStart,
		packetCount:    packetCount,
		payloadBytes:   uint32(payloadBytes),
		nativeUnits:    nativeUnits,
		completionSlot: completionIndex,
	}
	if packetCount != 0 {
		p.insertPacketSlot(slotIndex)
	}
	if packetCount != 0 {
		clear(p.packets[packetStart : packetStart+packetCount])
	}
	p.completions[completionIndex] = CompletionRecord{
		used:       true,
		slot:       token.Slot,
		generation: generation,
		endpoint:   endpoint,
	}
	p.nativeInUse += nativeUnits
	p.payloadInUse += uint32(payloadBytes)
	p.generationBase = generation
	return token, OK
}

// ResolveSubmit records the native submission decision exactly once. Rejection
// without an early native event releases the reservation without a completion.
// If a callback or retirement contradicts rejection, the pool faults; storage
// is
// quarantined until Retire proves native access/copyback has ended.
func (p *Pool) ResolveSubmit(token Token, accepted bool) Code {
	slot, code := p.slot(token)
	if code != OK {
		return code
	}
	if slot.state != slotSubmitting {
		p.markFault(slot)
		return AdapterFault
	}
	if !accepted {
		if slot.hasResult || slot.retired || slot.contradiction {
			p.markFault(slot)
			if slot.retired {
				p.releaseSlot(slot)
			} else {
				slot.state = slotQuarantined
			}
			return AdapterFault
		}
		p.releaseSlot(slot)
		return OK
	}
	slot.state = slotAccepted
	p.publishIfReady(slot)
	return OK
}

// Record records a native terminal outcome. It may arrive while submission is
// still Submitting, but remains invisible until acceptance and native
// retirement are both known. Packet outcomes are copied into the reservation
// made by Begin.
// A duplicate or malformed native record is an [AdapterFault] and never replaces
// the first recorded outcome.
func (p *Pool) Record(token Token, result Result) Code {
	slot, code := p.slot(token)
	if code != OK {
		return code
	}
	if slot.state == slotQuarantined {
		p.markFault(slot)
		return AdapterFault
	}
	if slot.state != slotSubmitting && slot.state != slotAccepted {
		p.markFault(slot)
		return AdapterFault
	}
	if slot.hasResult {
		p.markFault(slot)
		return AdapterFault
	}

	valid := true
	if result.Bytes < 0 || result.Bytes > len(slot.buffer) {
		result.Bytes = 0
		valid = false
	}
	if !validCode(result.Status) {
		valid = false
	}
	if len(result.Packets) != slot.packetCount {
		valid = false
	}
	packetBytes := 0
	for i := range slot.packetCount {
		packet := PacketResult{Status: AdapterFault}
		if i < len(result.Packets) {
			packet = result.Packets[i]
			if packet.Bytes < 0 || packet.Bytes > len(slot.buffer) ||
				packetBytes > len(slot.buffer)-packet.Bytes {
				packet.Bytes = 0
				packet.Status = AdapterFault
				valid = false
			} else {
				packetBytes += packet.Bytes
				if !validCode(packet.Status) {
					packet.Status = AdapterFault
					valid = false
				}
			}
		}
		p.packets[slot.packetStart+i] = packet
	}
	if slot.packetCount != 0 && packetBytes != result.Bytes {
		valid = false
	}
	result.Packets = nil
	if !valid {
		result.Status = AdapterFault
		slot.contradiction = true
		p.faulted = true
		p.accepting = false
	}
	slot.result = result
	slot.hasResult = true
	p.publishIfReady(slot)
	if !valid {
		return AdapterFault
	}
	return OK
}

// Retire is the explicit proof that native access has ended and all required
// copyback/invalidation is complete. A recorded result is not terminal until
// both Record and Retire have occurred after acceptance is known.
func (p *Pool) Retire(token Token) Code {
	slot, code := p.slot(token)
	if code != OK {
		return code
	}
	if slot.state == slotQuarantined {
		p.releaseSlot(slot)
		return AdapterFault
	}
	if slot.state != slotSubmitting && slot.state != slotAccepted {
		p.markFault(slot)
		return AdapterFault
	}
	if slot.retired {
		p.markFault(slot)
		return AdapterFault
	}
	slot.retired = true
	p.publishIfReady(slot)
	return OK
}

// Cancel requests that the adapter stop this request. It only sets a flag; it
// neither reports completion nor releases any lease. Once Record has happened,
// cancellation is too late to ask native code to stop. The native result
// remains
// authoritative if normal completion races cancellation.
func (p *Pool) Cancel(token Token) Code {
	slot, code := p.slot(token)
	if code != OK {
		return code
	}
	if slot.state != slotSubmitting && slot.state != slotAccepted {
		if slot.state == slotQuarantined {
			return AdapterFault
		}
		return InvalidState
	}
	if slot.hasResult || slot.retired {
		return InvalidState
	}
	slot.stopRequested = true
	return OK
}

// Peek returns a terminal completion without handing back its lease. Its
// Buffer and packet slice remain reserved until Take or Release. Packet results
// and the buffer must be treated as read-only while retained by the pool.
func (p *Pool) Peek(token Token) (Completion, Code) {
	slot, code := p.slot(token)
	if code != OK {
		return Completion{}, code
	}
	if slot.state != slotTerminal {
		return Completion{}, InvalidState
	}
	record := &p.completions[slot.completionSlot]
	if !p.recordMatches(record, token) || !record.ready {
		p.markFault(slot)
		return Completion{}, AdapterFault
	}
	return p.completion(slot, token, record, false, nil), OK
}

// Take copies packet outcomes into dst and releases the completion record,
// request slot, native and payload quotas, packet storage, and buffer lease. A
// short dst or a dst aliasing pool packet storage leaves the completion intact.
func (p *Pool) Take(token Token, dst []PacketResult) (Completion, Code) {
	slot, code := p.slot(token)
	if code != OK {
		return Completion{}, code
	}
	if slot.state != slotTerminal {
		return Completion{}, InvalidState
	}
	if len(dst) < slot.packetCount {
		return Completion{}, ShortBuffer
	}
	if slot.packetCount != 0 &&
		rangesOverlap(dst[:slot.packetCount], p.packets) {
		return Completion{}, Busy
	}
	record := &p.completions[slot.completionSlot]
	if !p.recordMatches(record, token) || !record.ready {
		p.markFault(slot)
		return Completion{}, AdapterFault
	}
	if slot.packetCount != 0 {
		copy(
			dst[:slot.packetCount],
			p.packets[slot.packetStart:slot.packetStart+slot.packetCount],
		)
	}
	completion := p.completion(slot, token, record, true, dst)
	p.releaseSlot(slot)
	return completion, OK
}

// Release hands back a terminal lease without copying or retaining its result.
// Callers that read packets through Peek must finish before Release.
func (p *Pool) Release(token Token) Code {
	slot, code := p.slot(token)
	if code != OK {
		return code
	}
	if slot.state != slotTerminal {
		return InvalidState
	}
	record := &p.completions[slot.completionSlot]
	if !p.recordMatches(record, token) || !record.ready {
		p.markFault(slot)
		return AdapterFault
	}
	p.releaseSlot(slot)
	return OK
}

// StopAccepting closes admission only. It does not cancel, synthesize a native
// result, retire native storage, or release existing leases. Existing accepted
// requests still require their actual Record and Retire events and handback.
func (p *Pool) StopAccepting() { p.accepting = false }

// Accepting reports whether Begin may reserve new work.
func (p *Pool) Accepting() bool { return p.accepting && !p.faulted }

func (p *Pool) slot(token Token) (*RequestSlot, Code) {
	if token.Generation == 0 || uint64(token.Slot) >= uint64(len(p.slots)) {
		return nil, Stale
	}
	slot := &p.slots[token.Slot]
	if slot.state == slotFree || slot.generation != token.Generation {
		return nil, Stale
	}
	return slot, OK
}

func (p *Pool) recordMatches(record *CompletionRecord, token Token) bool {
	return record.used && record.slot == token.Slot &&
		record.generation == token.Generation
}

func (p *Pool) publishIfReady(slot *RequestSlot) {
	if slot.state != slotAccepted || !slot.hasResult || !slot.retired {
		return
	}
	record := &p.completions[slot.completionSlot]
	if !record.used || record.generation != slot.generation {
		p.markFault(slot)
		return
	}
	result := slot.result
	if slot.contradiction {
		result.Status = AdapterFault
	}
	result.Packets = nil
	record.endpoint = slot.endpoint
	record.result = result
	record.stop = slot.stopRequested
	record.ready = true
	slot.state = slotTerminal
}

func (p *Pool) completion(
	slot *RequestSlot,
	token Token,
	record *CompletionRecord,
	take bool,
	dst []PacketResult,
) Completion {
	result := record.result
	if slot.packetCount == 0 {
		result.Packets = nil
	} else if take {
		result.Packets = dst[:slot.packetCount]
	} else {
		end := slot.packetStart + slot.packetCount
		result.Packets = p.packets[slot.packetStart:end:end]
	}
	return Completion{
		Token:         token,
		Endpoint:      record.endpoint,
		Buffer:        slot.buffer,
		Result:        result,
		StopRequested: record.stop,
	}
}

func (p *Pool) markFault(slot *RequestSlot) {
	p.faulted = true
	p.accepting = false
	slot.contradiction = true
}

func (p *Pool) releaseSlot(slot *RequestSlot) {
	if slot.packetCount != 0 {
		p.removePacketSlot(slot)
	}
	generation := slot.generation
	if slot.completionSlot >= 0 && slot.completionSlot < len(p.completions) {
		p.completions[slot.completionSlot] = CompletionRecord{}
	}
	for i := range slot.packetCount {
		p.packets[slot.packetStart+i] = PacketResult{}
	}
	if p.nativeInUse >= slot.nativeUnits {
		p.nativeInUse -= slot.nativeUnits
	} else {
		p.nativeInUse = 0
		p.faulted = true
		p.accepting = false
	}
	if p.payloadInUse >= slot.payloadBytes {
		p.payloadInUse -= slot.payloadBytes
	} else {
		p.payloadInUse = 0
		p.faulted = true
		p.accepting = false
	}
	*slot = RequestSlot{generation: generation}
}

func (p *Pool) packetRange(count int) (int, bool) {
	if count == 0 {
		return 0, true
	}
	if count > len(p.packets) {
		return 0, false
	}
	candidate := 0
	for index := p.packetHead; index >= 0; index = p.slots[index].packetNext {
		slot := &p.slots[index]
		if candidate+count <= slot.packetStart {
			return candidate, true
		}
		candidate = slot.packetStart + slot.packetCount
	}
	if candidate <= len(p.packets)-count {
		return candidate, true
	}
	return 0, false
}

func (p *Pool) insertPacketSlot(index int) {
	slot := &p.slots[index]
	previous := -1
	current := p.packetHead
	for current >= 0 && p.slots[current].packetStart < slot.packetStart {
		previous = current
		current = p.slots[current].packetNext
	}
	slot.packetNext = current
	if previous < 0 {
		p.packetHead = index
	} else {
		p.slots[previous].packetNext = index
	}
}

func (p *Pool) removePacketSlot(slot *RequestSlot) {
	previous := -1
	current := p.packetHead
	for current >= 0 && &p.slots[current] != slot {
		previous = current
		current = p.slots[current].packetNext
	}
	if current < 0 {
		return
	}
	if previous < 0 {
		p.packetHead = p.slots[current].packetNext
	} else {
		p.slots[previous].packetNext = p.slots[current].packetNext
	}
}

func (p *Pool) overlapsActive(buffer []byte) bool {
	if len(buffer) == 0 {
		return false
	}
	for i := range p.slots {
		slot := &p.slots[i]
		if slot.state != slotFree && rangesOverlap(buffer, slot.buffer) {
			return true
		}
	}
	return false
}

func rangesOverlap[A any](a, b []A) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	ap := uintptr(unsafe.Pointer(unsafe.SliceData(a)))
	bp := uintptr(unsafe.Pointer(unsafe.SliceData(b)))
	al := uintptr(len(a)) * unsafe.Sizeof(a[0])
	bl := uintptr(len(b)) * unsafe.Sizeof(b[0])
	if ap <= bp {
		return bp-ap < al
	}
	return ap-bp < bl
}

func validCode(code Code) bool { return code <= MissedService }
