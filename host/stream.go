package host

import (
	"unsafe"

	"github.com/ardnew/softusb/usb"
)

// StreamSlot is caller-supplied, opaque storage. Do not copy or modify it while
// its Stream is initialized. One Stream and its Pool have one logical owner.
type StreamSlot struct {
	buffer      []byte
	token       usb.Token
	generation  uint64
	state       uint8
	cancelled   bool
	quarantined bool
}

const (
	streamIdle uint8 = iota
	streamPending
	streamReady
	streamHeld
)

// StreamTicket identifies a consumer-held buffer in the Stream that issued it.
// It is not interchangeable with a Pool token or a ticket from another Stream.
type StreamTicket struct {
	Slot       uint32
	Generation uint64
}

// StreamCompletion hands buffer ownership to the consumer until Release. The
// packet destination supplied to Next belongs to the consumer, not the Stream.
type StreamCompletion struct {
	Ticket StreamTicket
	usb.Completion
}

// StreamState describes owned buffers, including results not yet handed back.
// Stopped is not drained: Pending, Ready, and Held must all reach zero first.
type StreamState struct {
	Running              bool
	Pending, Ready, Held int
	LastError            usb.Code
}

// StreamStats counts observed native results, never host-clock guesses about
// missed service. Requests includes retained AdapterFault reservation tokens.
type StreamStats struct {
	Requests, Completed           uint64
	FailedRequests, FailedPackets uint64
	MissedRequests, MissedPackets uint64
}

// Stream keeps a bounded queue filled only when the consumer releases a buffer.
// Submit binds backend-specific endpoint, packet geometry, and scheduling. It
// obeys Runtime.Submit's token/acceptance contract. Cancel obeys
// Runtime.Cancel.
// Native Poll/Drain remains external; Pump only inspects terminal Pool results.
// Neither a queue nor ASAP scheduling promises uninterrupted bus service.
// Do not copy an initialized Stream, reinitialize its Pool, or take its tokens
// through the Pool directly. Original buffer views remain inaccessible except
// through a consumer-held completion, until the Stream has stopped and drained.
type Stream struct {
	pool        *usb.Pool
	slots       []StreamSlot
	submit      func(int, []byte) (usb.Token, usb.Code)
	cancel      func(usb.Token) usb.Code
	serial      uint64
	next        int
	running     bool
	initialized bool
	last        usb.Code
	stats       StreamStats
}

// Init copies buffer descriptors into slots, borrowing only each buffer's
// length (not its spare capacity).
// No two borrowed byte ranges may overlap.
//
// Storage is reusable only after Stop and complete drain, including
// consumer-held buffers.
// Ticket generations survive reinitialization.
// Statistics start a new interval.
func (s *Stream) Init(
	pool *usb.Pool,
	slots []StreamSlot,
	buffers [][]byte,
	submit func(int, []byte) (usb.Token, usb.Code),
	cancel func(usb.Token) usb.Code,
) usb.Code {
	if s.initialized {
		if s.running {
			return usb.Busy
		}
		for i := range s.slots {
			if s.slots[i].state != streamIdle {
				return usb.Busy
			}
		}
	}
	if pool == nil || submit == nil || cancel == nil || len(slots) == 0 ||
		len(slots) != len(buffers) || uint64(len(slots)) > uint64(^uint32(0)) {
		return usb.Malformed
	}
	for i, buffer := range buffers {
		for j := 0; j < i; j++ {
			if streamBuffersOverlap(buffer, buffers[j]) {
				return usb.Busy
			}
		}
	}
	for i, buffer := range buffers {
		slots[i] = StreamSlot{buffer: buffer[:len(buffer):len(buffer)]}
	}
	s.pool, s.slots, s.submit, s.cancel = pool, slots, submit, cancel
	s.next, s.running, s.last = 0, false, usb.OK
	s.stats = StreamStats{}
	s.initialized = true
	return usb.OK
}

// Start primes every buffer. If any submission fails, already retained requests
// are cancelled but remain owned until native retirement and consumer drain.
func (s *Stream) Start() usb.Code {
	if !s.initialized {
		return usb.InvalidState
	}
	if s.running {
		return usb.Busy
	}
	for i := range s.slots {
		if s.slots[i].state != streamIdle {
			return usb.Busy
		}
	}
	s.running, s.last = true, usb.OK
	for i := range s.slots {
		if c := s.queue(i); c != usb.OK {
			s.last = c
			_ = s.Stop()
			return c
		}
	}
	return usb.OK
}

func (s *Stream) queue(index int) usb.Code {
	if s.serial == ^uint64(0) {
		return usb.Exhausted
	}
	s.serial++
	slot := &s.slots[index]
	slot.generation = s.serial
	token, c := s.submit(index, slot.buffer)
	if token.Generation != 0 || c == usb.OK {
		// Even a contradictory accepted result must not recycle the buffer.
		slot.token, slot.state, slot.cancelled = token, streamPending, false
		slot.quarantined = c == usb.AdapterFault
		s.stats.Requests++
		if token.Generation == 0 || (c != usb.OK && c != usb.AdapterFault) {
			return usb.AdapterFault
		}
	}
	return c
}

// Pump observes each new terminal result once. Completion order is slot scan
// order, not a native timestamp. An inspection failure stops admission and asks
// the remaining requests to stop; ownership still requires explicit drain.
func (s *Stream) Pump() (int, usb.Code) {
	if !s.initialized {
		return 0, usb.InvalidState
	}
	n, first := 0, usb.OK
	for i := range s.slots {
		slot := &s.slots[i]
		if slot.state != streamPending {
			continue
		}
		completion, c := s.pool.Peek(slot.token)
		if c == usb.OK {
			s.ready(slot, completion)
			n++
		} else if c == usb.Stale && slot.quarantined {
			// Pool releases a rejected contradictory reservation only after
			// retirement. Its invalid result cannot become a completion.
			slot.state = streamIdle
		} else if c != usb.InvalidState && first == usb.OK {
			first = c
		}
	}
	if first != usb.OK {
		s.last = first
		_ = s.Stop()
	}
	return n, first
}

func (s *Stream) ready(slot *StreamSlot, completion usb.Completion) {
	slot.state = streamReady
	s.stats.Completed++
	if completion.Result.Status != usb.OK {
		s.stats.FailedRequests++
	}
	if completion.Result.Status == usb.MissedService {
		s.stats.MissedRequests++
	}
	for _, packet := range completion.Result.Packets {
		if packet.Status != usb.OK {
			s.stats.FailedPackets++
		}
		if packet.Status == usb.MissedService {
			s.stats.MissedPackets++
		}
	}
}

// Next hands back one ready result, fairly scanning buffers. Busy means none is
// ready. A short or aliased packet destination leaves the result available for
// retry. Next never polls native I/O and never silently releases a buffer.
func (s *Stream) Next(packets []usb.PacketResult) (StreamCompletion, usb.Code) {
	if !s.initialized {
		return StreamCompletion{}, usb.InvalidState
	}
	for offset := range len(s.slots) {
		i := (s.next + offset) % len(s.slots)
		slot := &s.slots[i]
		if slot.state != streamReady {
			continue
		}
		completion, c := s.pool.Take(slot.token, packets)
		if c != usb.OK {
			return StreamCompletion{}, c
		}
		slot.state = streamHeld
		s.next = (i + 1) % len(s.slots)
		return StreamCompletion{
			Ticket: StreamTicket{
				Slot:       uint32(i),
				Generation: slot.generation,
			},
			Completion: completion,
		}, usb.OK
	}
	return StreamCompletion{}, usb.Busy
}

// Release ends consumer access and, while running, refills this one buffer. The
// consumer may change an OUT buffer before Release. A failed refill stops new
// admission and cancels other retained requests, without losing their results.
// Native completion failures are not retried implicitly: the consumer chooses
// whether to Stop or to Release and submit the next operation.
func (s *Stream) Release(ticket StreamTicket) usb.Code {
	if !s.initialized {
		return usb.InvalidState
	}
	if ticket.Generation == 0 || uint64(ticket.Slot) >= uint64(len(s.slots)) {
		return usb.Stale
	}
	slot := &s.slots[ticket.Slot]
	if slot.state != streamHeld || slot.generation != ticket.Generation {
		return usb.Stale
	}
	slot.state = streamIdle
	if !s.running {
		return usb.OK
	}
	if c := s.queue(int(ticket.Slot)); c != usb.OK {
		s.last = c
		_ = s.Stop()
		return c
	}
	return usb.OK
}

// Stop requests cancellation, not retirement. Repeated calls do not duplicate
// accepted cancellation requests, but can retry a rejected cancellation. It
// affects only this Stream's tokens, not admission to the shared Pool. A ready
// result and a consumer-held buffer remain available until Next and Release.
func (s *Stream) Stop() usb.Code {
	if !s.initialized {
		return usb.InvalidState
	}
	s.running = false
	first := usb.OK
	for i := range s.slots {
		slot := &s.slots[i]
		if slot.state != streamPending {
			continue
		}
		completion, c := s.pool.Peek(slot.token)
		if c == usb.OK {
			s.ready(slot, completion)
			continue
		}
		if c == usb.Stale && slot.quarantined {
			slot.state = streamIdle
			continue
		}
		if c == usb.InvalidState {
			if slot.cancelled {
				continue
			}
			c = s.cancel(slot.token)
			switch c {
			case usb.OK:
				slot.cancelled = true
			case usb.InvalidState:
				completion, c = s.pool.Peek(slot.token)
				if c == usb.OK {
					s.ready(slot, completion)
					continue
				}
				if c == usb.InvalidState {
					continue
				}
			}
		}
		if c != usb.OK && first == usb.OK {
			first = c
		}
	}
	if first != usb.OK && s.last == usb.OK {
		s.last = first
	}
	return first
}

func (s *Stream) Snapshot() StreamState {
	state := StreamState{Running: s.running, LastError: s.last}
	for i := range s.slots {
		switch s.slots[i].state {
		case streamPending:
			state.Pending++
		case streamReady:
			state.Ready++
		case streamHeld:
			state.Held++
		}
	}
	return state
}

func (s *Stream) Stats() StreamStats { return s.stats }

func streamBuffersOverlap(a, b []byte) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	ap := uintptr(unsafe.Pointer(unsafe.SliceData(a)))
	bp := uintptr(unsafe.Pointer(unsafe.SliceData(b)))
	if ap <= bp {
		return bp-ap < uintptr(len(a))
	}
	return ap-bp < uintptr(len(b))
}
