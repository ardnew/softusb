// Package internal contains portable ownership helpers used by the Darwin
// bridge.
package internal

import "sync/atomic"

// Event is a callback record. It contains integers only; it never retains Go
// pointers or copies a transfer payload.
type Event struct {
	PoolSlot   uint32
	NativeSlot uint32
	Generation uint64
	Status     int32
	Bytes      uint64
}

// EventQueue has fixed capacity. The capacity must be at least the number of
// simultaneously accepted native requests, because each accepted request has
// exactly one terminal callback.
type EventQueue struct {
	events   chan Event
	overflow atomic.Bool
}

func NewEventQueue(capacity int) *EventQueue {
	if capacity < 1 {
		panic("darwin: callback queue capacity must be positive")
	}
	return &EventQueue{events: make(chan Event, capacity)}
}

// Push is callback-safe and never waits for the owner. A false result indicates
// a violated capacity or duplicate-callback invariant; callers must fault the
// adapter and retain all potentially accessed native storage.
func (q *EventQueue) Push(event Event) bool {
	select {
	case q.events <- event:
		return true
	default:
		q.overflow.Store(true)
		return false
	}
}

func (q *EventQueue) Pop() (Event, bool) {
	select {
	case event := <-q.events:
		return event, true
	default:
		return Event{}, false
	}
}

// WaitPop blocks only the owner, never a native completion callback.
func (q *EventQueue) WaitPop() Event { return <-q.events }

func (q *EventQueue) Overflowed() bool { return q.overflow.Load() }
func (q *EventQueue) Len() int         { return len(q.events) }
