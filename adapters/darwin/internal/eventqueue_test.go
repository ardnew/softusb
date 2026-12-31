package internal

import "testing"

func TestEventQueueBoundedFIFO(t *testing.T) {
	q := NewEventQueue(2)
	first := Event{
		PoolSlot:   3,
		NativeSlot: 1,
		Generation: 7,
		Status:     -9,
		Bytes:      11,
	}
	second := Event{
		PoolSlot:   4,
		NativeSlot: 0,
		Generation: 2,
		Status:     0,
		Bytes:      0,
	}
	if !q.Push(first) || !q.Push(second) {
		t.Fatal("queue rejected an event within its fixed capacity")
	}
	if q.Push(Event{PoolSlot: 99}) {
		t.Fatal("queue accepted an event beyond its fixed capacity")
	}
	if !q.Overflowed() {
		t.Fatal("capacity violation was not retained")
	}
	if got, ok := q.Pop(); !ok || got != first {
		t.Fatalf("first event = %#v, %v; want %#v", got, ok, first)
	}
	if got, ok := q.Pop(); !ok || got != second {
		t.Fatalf("second event = %#v, %v; want %#v", got, ok, second)
	}
	if _, ok := q.Pop(); ok {
		t.Fatal("empty queue returned an event")
	}
}
