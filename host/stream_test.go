package host

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

type streamRig struct {
	pool        usb.Pool
	stream      Stream
	slots       [3]StreamSlot
	buffers     [3][8]byte
	views       [3][]byte
	tokens      [3]usb.Token
	submits     [3]int
	cancels     [3]int
	attempts    int
	rejectAt    int
	rejectCode  usb.Code
	packets     int
	synchronous bool
	cancelFails bool
	quarantine  bool
}

func newStreamRig(t *testing.T, count, packets int) *streamRig {
	t.Helper()
	r := &streamRig{packets: packets}
	streamCode(t, r.pool.Init(
		make([]usb.RequestSlot, 4), make([]usb.CompletionRecord, 4),
		make([]usb.PacketResult, 8), 4, 32,
	), usb.OK)
	for i := range count {
		r.views[i] = r.buffers[i][:]
	}
	streamCode(t, r.stream.Init(
		&r.pool, r.slots[:count], r.views[:count],
		func(i int, buffer []byte) (usb.Token, usb.Code) {
			r.attempts++
			if r.attempts == r.rejectAt {
				return usb.Token{}, r.rejectCode
			}
			token, c := r.pool.Begin(usb.EndpointID{
				Attachment: usb.AttachmentID{Generation: 1}, Epoch: 1,
				Address: 0x81,
			}, buffer, packets, 1)
			if c != usb.OK {
				return token, c
			}
			r.tokens[i] = token
			r.submits[i]++
			if r.quarantine {
				streamCode(t, r.pool.Record(token, usb.Result{}), usb.OK)
				streamCode(
					t,
					r.pool.ResolveSubmit(token, false),
					usb.AdapterFault,
				)
				return token, usb.AdapterFault
			}
			if r.synchronous {
				streamCode(t, r.pool.Record(token, usb.Result{
					Bytes: 2, Status: usb.OK,
				}), usb.OK)
				streamCode(t, r.pool.Retire(token), usb.OK)
			}
			streamCode(t, r.pool.ResolveSubmit(token, true), usb.OK)
			return token, usb.OK
		},
		func(token usb.Token) usb.Code {
			for i, current := range r.tokens {
				if current != token {
					continue
				}
				r.cancels[i]++
				if c := r.pool.Cancel(token); c != usb.OK {
					return c
				}
				if i == 0 && r.cancelFails && r.cancels[i] == 1 {
					return usb.IOFailure
				}
				return usb.OK
			}
			return usb.Stale
		},
	), usb.OK)
	return r
}

func streamCode(t *testing.T, got, want usb.Code) {
	t.Helper()
	if got != want {
		t.Fatalf("got %v; want %v", got, want)
	}
}

func (r *streamRig) finish(t *testing.T, index int, result usb.Result) {
	t.Helper()
	streamCode(t, r.pool.Record(r.tokens[index], result), usb.OK)
	streamCode(t, r.pool.Retire(r.tokens[index]), usb.OK)
}

func TestStreamConsumerLeaseAndSynchronousCompletion(t *testing.T) {
	r := newStreamRig(t, 2, 0)
	r.synchronous = true
	streamCode(t, r.stream.Start(), usb.OK)
	if n, c := r.stream.Pump(); n != 2 || c != usb.OK {
		t.Fatal(n, c)
	}
	first, c := r.stream.Next(nil)
	streamCode(t, c, usb.OK)
	second, c := r.stream.Next(nil)
	streamCode(t, c, usb.OK)
	if first.Ticket.Slot == second.Ticket.Slot ||
		r.stream.Snapshot().Held != 2 {
		t.Fatal("completion handback did not retain two distinct leases")
	}
	for range 10 {
		if n, c := r.stream.Pump(); n != 0 || c != usb.OK {
			t.Fatal(n, c)
		}
	}
	if r.submits != [3]int{1, 1, 0} {
		t.Fatal("a consumer-held buffer was resubmitted", r.submits)
	}
	streamCode(t, r.stream.Release(second.Ticket), usb.OK)
	streamCode(t, r.stream.Release(second.Ticket), usb.Stale)
	if r.submits[first.Ticket.Slot] != 1 || r.submits[second.Ticket.Slot] != 2 {
		t.Fatal("refill reused the wrong lease", r.submits)
	}
	streamCode(t, r.stream.Stop(), usb.OK)
	streamCode(t, r.stream.Release(first.Ticket), usb.OK)
	last, c := r.stream.Next(nil)
	streamCode(t, c, usb.OK)
	streamCode(t, r.stream.Release(last.Ticket), usb.OK)
	if state := r.stream.Snapshot(); state.Pending+state.Ready+state.Held != 0 {
		t.Fatal(state)
	}
}

func TestStreamPartialStartAndDeferredCancellation(t *testing.T) {
	r := newStreamRig(t, 3, 0)
	r.rejectAt, r.rejectCode = 3, usb.Exhausted
	streamCode(t, r.stream.Start(), usb.Exhausted)
	if state := r.stream.Snapshot(); state.Running || state.Pending != 2 {
		t.Fatal(state)
	}
	streamCode(t, r.stream.Start(), usb.Busy)
	if _, c := r.stream.Next(nil); c != usb.Busy {
		t.Fatal("cancel intent prematurely handed back storage", c)
	}
	streamCode(t, r.stream.Stop(), usb.OK)
	if r.cancels != [3]int{1, 1, 0} {
		t.Fatal("accepted cancels repeated", r.cancels)
	}
	// The cancellation race is decided by native results, not intent.
	r.finish(t, 0, usb.Result{Bytes: 3, Status: usb.OK})
	r.finish(t, 1, usb.Result{Status: usb.Cancelled, Cause: -2})
	if n, c := r.stream.Pump(); n != 2 || c != usb.OK {
		t.Fatal(n, c)
	}
	first, c := r.stream.Next(nil)
	streamCode(t, c, usb.OK)
	if first.Result.Status != usb.OK || first.Result.Bytes != 3 ||
		!first.StopRequested {
		t.Fatal(first)
	}
	streamCode(t, r.stream.Release(first.Ticket), usb.OK)
	second, c := r.stream.Next(nil)
	streamCode(t, c, usb.OK)
	if second.Result.Status != usb.Cancelled || second.Result.Cause != -2 {
		t.Fatal(second)
	}
	streamCode(t, r.stream.Release(second.Ticket), usb.OK)
	if state := r.stream.Snapshot(); state.Pending+state.Ready+state.Held != 0 {
		t.Fatal(state)
	}
}

func TestStreamStopWaitsForRecordedResultRetirement(t *testing.T) {
	r := newStreamRig(t, 1, 0)
	streamCode(t, r.stream.Start(), usb.OK)
	streamCode(t, r.pool.Record(r.tokens[0], usb.Result{
		Bytes: 1, Status: usb.OK,
	}), usb.OK)
	streamCode(t, r.stream.Stop(), usb.OK)
	if state := r.stream.Snapshot(); state.Running || state.Pending != 1 ||
		state.Ready != 0 || state.LastError != usb.OK || r.cancels[0] != 1 {
		t.Fatal(state, r.cancels)
	}
	streamCode(t, r.pool.Retire(r.tokens[0]), usb.OK)
	streamCode(t, r.stream.Stop(), usb.OK)
	if state := r.stream.Snapshot(); state.Pending != 0 || state.Ready != 1 ||
		state.LastError != usb.OK {
		t.Fatal(state)
	}
}

func TestStreamRefillFailureStopsOtherRequests(t *testing.T) {
	r := newStreamRig(t, 3, 0)
	r.rejectAt, r.rejectCode = 4, usb.Disconnected
	streamCode(t, r.stream.Start(), usb.OK)
	r.finish(t, 0, usb.Result{Bytes: 4, Status: usb.OK})
	_, c := r.stream.Pump()
	streamCode(t, c, usb.OK)
	first, c := r.stream.Next(nil)
	streamCode(t, c, usb.OK)
	streamCode(t, r.stream.Release(first.Ticket), usb.Disconnected)
	state := r.stream.Snapshot()
	if state.Running || state.Pending != 2 || state.Held != 0 ||
		state.LastError != usb.Disconnected || r.cancels != [3]int{0, 1, 1} {
		t.Fatal(state, r.cancels)
	}
	for _, i := range []int{1, 2} {
		r.finish(t, i, usb.Result{Status: usb.Cancelled})
	}
	_, c = r.stream.Pump()
	streamCode(t, c, usb.OK)
	for range 2 {
		completion, c := r.stream.Next(nil)
		streamCode(t, c, usb.OK)
		streamCode(t, r.stream.Release(completion.Ticket), usb.OK)
	}
	if r.attempts != 4 {
		t.Fatal("a stopped stream retried native admission", r.attempts)
	}
}

func TestStreamPacketResultsWaitForRetirementAndRetryShortDestination(
	t *testing.T,
) {
	r := newStreamRig(t, 1, 2)
	streamCode(t, r.stream.Start(), usb.OK)
	result := usb.Result{
		Bytes: 2, Status: usb.IOFailure, Cause: -18,
		Packets: []usb.PacketResult{
			{Bytes: 2, Status: usb.OK}, {Status: usb.MissedService, Cause: -99},
		},
	}
	streamCode(t, r.pool.Record(r.tokens[0], result), usb.OK)
	if n, c := r.stream.Pump(); n != 0 || c != usb.OK {
		t.Fatal("native storage still owned", n, c)
	}
	streamCode(t, r.pool.Retire(r.tokens[0]), usb.OK)
	if n, c := r.stream.Pump(); n != 1 || c != usb.OK {
		t.Fatal(n, c)
	}
	if _, c := r.stream.Next(
		make([]usb.PacketResult, 1),
	); c != usb.ShortBuffer {
		t.Fatal(c)
	}
	if r.stream.Snapshot().Ready != 1 {
		t.Fatal("short destination consumed a result")
	}
	var packets [2]usb.PacketResult
	completion, c := r.stream.Next(packets[:])
	streamCode(t, c, usb.OK)
	if completion.Result.Bytes != 2 || completion.Result.Cause != -18 ||
		packets[0].Bytes != 2 || packets[1].Status != usb.MissedService ||
		packets[1].Cause != -99 {
		t.Fatal(completion, packets)
	}
	streamCode(t, r.stream.Stop(), usb.OK)
	streamCode(t, r.stream.Release(completion.Ticket), usb.OK)
	if stats := r.stream.Stats(); stats != (StreamStats{
		Requests: 1, Completed: 1, FailedRequests: 1, FailedPackets: 1,
		MissedPackets: 1,
	}) {
		t.Fatal("only explicit native packet evidence counts as missed", stats)
	}
}

func TestStreamCancellationRetryAndIndependentPoolAdmission(t *testing.T) {
	r := newStreamRig(t, 2, 0)
	r.cancelFails = true
	streamCode(t, r.stream.Start(), usb.OK)
	streamCode(t, r.stream.Stop(), usb.IOFailure)
	streamCode(t, r.stream.Stop(), usb.OK)
	if r.cancels != [3]int{2, 1, 0} || r.stream.Snapshot().Pending != 2 {
		t.Fatal(r.cancels, r.stream.Snapshot())
	}
	// Stopping one stream must not stop other users of the shared Pool.
	other, c := r.pool.Begin(usb.EndpointID{
		Attachment: usb.AttachmentID{Generation: 2}, Epoch: 1, Address: 0x81,
	}, make([]byte, 1), 0, 1)
	streamCode(t, c, usb.OK)
	streamCode(t, r.pool.ResolveSubmit(other, false), usb.OK)
}

func TestStreamTicketsSurviveRestartAndReinitialization(t *testing.T) {
	r := newStreamRig(t, 1, 0)
	streamCode(t, r.stream.Start(), usb.OK)
	r.finish(t, 0, usb.Result{})
	_, c := r.stream.Pump()
	streamCode(t, c, usb.OK)
	old, c := r.stream.Next(nil)
	streamCode(t, c, usb.OK)
	streamCode(t, r.stream.Stop(), usb.OK)
	streamCode(t, r.stream.Start(), usb.Busy)
	streamCode(t, r.stream.Init(&r.pool, r.slots[:1], r.views[:1],
		r.stream.submit, r.stream.cancel), usb.Busy)
	streamCode(t, r.stream.Release(old.Ticket), usb.OK)
	streamCode(t, r.stream.Init(&r.pool, r.slots[:1], r.views[:1],
		r.stream.submit, r.stream.cancel), usb.OK)
	streamCode(t, r.stream.Start(), usb.OK)
	r.finish(t, 0, usb.Result{})
	_, c = r.stream.Pump()
	streamCode(t, c, usb.OK)
	current, c := r.stream.Next(nil)
	streamCode(t, c, usb.OK)
	streamCode(t, r.stream.Release(old.Ticket), usb.Stale)
	if r.stream.Snapshot().Held != 1 || current.Ticket == old.Ticket {
		t.Fatal("old ticket released a new lease")
	}
	streamCode(t, r.stream.Stop(), usb.OK)
	streamCode(t, r.stream.Release(current.Ticket), usb.OK)
}

func TestStreamQuarantineRetainsBufferUntilNativeRetirement(t *testing.T) {
	r := newStreamRig(t, 1, 0)
	r.quarantine = true
	streamCode(t, r.stream.Start(), usb.AdapterFault)
	if state := r.stream.Snapshot(); state.Running || state.Pending != 1 {
		t.Fatal(state)
	}
	streamCode(t, r.stream.Start(), usb.Busy)
	if _, c := r.stream.Next(nil); c != usb.Busy {
		t.Fatal("invalid native result became a completion", c)
	}
	streamCode(t, r.pool.Retire(r.tokens[0]), usb.AdapterFault)
	if n, c := r.stream.Pump(); n != 0 || c != usb.OK {
		t.Fatal(n, c)
	}
	state := r.stream.Snapshot()
	if state.Pending+state.Ready+state.Held != 0 ||
		state.LastError != usb.AdapterFault {
		t.Fatal("retired quarantine was not handed back", state)
	}
}

func TestStreamRejectsOverlappingBuffersBeforeSubmission(t *testing.T) {
	r := newStreamRig(t, 1, 0)
	var slots [2]StreamSlot
	var backing [8]byte
	streamCode(t, r.stream.Init(&r.pool, slots[:], [][]byte{
		backing[:5], backing[4:],
	}, r.stream.submit, r.stream.cancel), usb.Busy)
	if r.attempts != 0 {
		t.Fatal("overlapping buffers reached native admission")
	}
}

func TestStreamTicketExhaustionNeverWraps(t *testing.T) {
	r := newStreamRig(t, 1, 0)
	r.stream.serial = ^uint64(0) - 1
	streamCode(t, r.stream.Start(), usb.OK)
	r.finish(t, 0, usb.Result{})
	_, c := r.stream.Pump()
	streamCode(t, c, usb.OK)
	last, c := r.stream.Next(nil)
	streamCode(t, c, usb.OK)
	streamCode(t, r.stream.Release(last.Ticket), usb.Exhausted)
	if state := r.stream.Snapshot(); state.Running ||
		state.Pending+state.Ready+state.Held != 0 {
		t.Fatal(state)
	}
	streamCode(t, r.stream.Start(), usb.Exhausted)
	if r.attempts != 1 {
		t.Fatal("ticket generation wrapped into a new native request")
	}
}
