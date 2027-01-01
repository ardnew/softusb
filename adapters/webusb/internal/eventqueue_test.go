package internal

import (
	"testing"
	"time"

	"github.com/ardnew/softusb/usb"
)

func TestEventQueueBoundedFIFO(t *testing.T) {
	q := NewEventQueue(2)
	first := Event{
		PoolSlot:   3,
		NativeSlot: 1,
		Generation: 7,
		Status:     usb.IOFailure,
		Cause:      -9,
		Bytes:      11,
		IsoPackets: 2,
	}
	second := Event{
		PoolSlot:   4,
		NativeSlot: 0,
		Generation: 2,
		Status:     usb.OK,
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

func TestEventQueueWaitPop(t *testing.T) {
	q := NewEventQueue(1)
	started := make(chan struct{})
	got := make(chan Event, 1)
	go func() {
		close(started)
		got <- q.WaitPop()
	}()
	<-started
	want := Event{PoolSlot: 5, Status: usb.Disconnected, Cause: 12}
	if !q.Push(want) {
		t.Fatal("queue rejected event")
	}
	select {
	case event := <-got:
		if event != want {
			t.Fatalf("WaitPop() = %#v; want %#v", event, want)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitPop did not wake after Push")
	}
}

func TestEventQueueNonPositiveCapacityPanics(t *testing.T) {
	for _, capacity := range []int{0, -1} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("NewEventQueue(%d) did not panic", capacity)
				}
			}()
			NewEventQueue(capacity)
		}()
	}
}
