package usb

import "testing"

func testEndpoint() EndpointID {
	return EndpointID{
		Attachment: AttachmentID{Domain: 2, Slot: 5, Generation: 11},
		Epoch:      17,
		Address:    EndpointAddress(0x81),
	}
}

func initTestPool(
	t *testing.T,
	p *Pool,
	slots []RequestSlot,
	records []CompletionRecord,
	packets []PacketResult,
	native, payload uint32,
) {
	t.Helper()
	if got := p.Init(slots, records, packets, native, payload); got != OK {
		t.Fatalf("Init() = %v, want %v", got, OK)
	}
}

func TestPoolEarlyCompletionWaitsForAcceptanceAndRetirement(t *testing.T) {
	var p Pool
	initTestPool(
		t,
		&p,
		make([]RequestSlot, 1),
		make([]CompletionRecord, 1),
		make([]PacketResult, 2),
		3,
		8,
	)
	buffer := make([]byte, 8)
	token, code := p.Begin(testEndpoint(), buffer, 2, 2)
	if code != OK {
		t.Fatalf("Begin() = %v, want %v", code, OK)
	}

	packets := []PacketResult{
		{Bytes: 2, Status: OK, Cause: -31},
		{Bytes: 1, Status: Disconnected, Cause: -32},
	}
	result := Result{Bytes: 3, Status: IOFailure, Cause: -19, Packets: packets}
	if code = p.Record(token, result); code != OK {
		t.Fatalf("Record() = %v, want %v", code, OK)
	}
	packets[0].Bytes = 7
	if _, code = p.Peek(token); code != InvalidState {
		t.Fatalf(
			"Peek before acceptance/retirement = %v, want %v",
			code,
			InvalidState,
		)
	}
	if code = p.Retire(token); code != OK {
		t.Fatalf("Retire() = %v, want %v", code, OK)
	}
	if _, code = p.Peek(token); code != InvalidState {
		t.Fatalf("Peek before acceptance = %v, want %v", code, InvalidState)
	}
	if code = p.ResolveSubmit(token, true); code != OK {
		t.Fatalf("ResolveSubmit(true) = %v, want %v", code, OK)
	}

	completion, code := p.Peek(token)
	if code != OK {
		t.Fatalf("Peek() = %v, want %v", code, OK)
	}
	if completion.Result.Bytes != 3 || completion.Result.Status != IOFailure ||
		completion.Result.Cause != -19 {
		t.Fatalf(
			"terminal result lost partial/error outcome: %+v",
			completion.Result,
		)
	}
	if len(completion.Result.Packets) != 2 ||
		completion.Result.Packets[0].Bytes != 2 ||
		completion.Result.Packets[1].Status != Disconnected ||
		completion.Result.Packets[1].Cause != -32 {
		t.Fatalf(
			"packet outcomes were not retained from Record: %+v",
			completion.Result.Packets,
		)
	}
	if &completion.Buffer[0] != &buffer[0] {
		t.Fatal("completion did not retain the borrowed buffer")
	}

	if code = p.Release(token); code != OK {
		t.Fatalf("Release() = %v, want %v", code, OK)
	}
	if _, code = p.Peek(token); code != Stale {
		t.Fatalf("Peek after handback = %v, want %v", code, Stale)
	}
}

func TestPoolContradictoryAggregateFailsClosedAndPreservesCause(t *testing.T) {
	var p Pool
	initTestPool(
		t,
		&p,
		make([]RequestSlot, 1),
		make([]CompletionRecord, 1),
		make([]PacketResult, 1),
		0,
		4,
	)
	token, code := p.Begin(testEndpoint(), make([]byte, 4), 1, 0)
	if code != OK {
		t.Fatalf("Begin() = %v, want %v", code, OK)
	}
	if code = p.ResolveSubmit(token, true); code != OK {
		t.Fatalf("ResolveSubmit(true) = %v, want %v", code, OK)
	}
	if code = p.Record(
		token,
		Result{
			Bytes:  2,
			Status: IOFailure,
			Cause:  -19,
			Packets: []PacketResult{
				{Bytes: 1, Status: Disconnected, Cause: -32},
			},
		},
	); code != AdapterFault {
		t.Fatalf(
			"inconsistent aggregate Record() = %v, want %v",
			code,
			AdapterFault,
		)
	}
	if p.Accepting() {
		t.Fatal("inconsistent native result did not fail closed")
	}
	if code = p.Retire(token); code != OK {
		t.Fatalf("Retire() = %v, want %v", code, OK)
	}
	completion, code := p.Peek(token)
	if code != OK || completion.Result.Status != AdapterFault ||
		completion.Result.Bytes != 2 ||
		completion.Result.Cause != -19 {
		t.Fatalf(
			"contradiction lost partial result/cause: completion=%+v code=%v",
			completion,
			code,
		)
	}
	if len(completion.Result.Packets) != 1 ||
		completion.Result.Packets[0].Bytes != 1 ||
		completion.Result.Packets[0].Cause != -32 {
		t.Fatalf(
			"contradiction lost packet result/cause: %+v",
			completion.Result.Packets,
		)
	}
	if code = p.Release(token); code != OK {
		t.Fatalf("Release() = %v, want %v", code, OK)
	}
}

func TestPoolJointReservationAndUndrainedResultExhaustion(t *testing.T) {
	var p Pool
	initTestPool(
		t,
		&p,
		make([]RequestSlot, 2),
		make([]CompletionRecord, 1),
		make([]PacketResult, 1),
		2,
		4,
	)
	buffer := make([]byte, 4)
	if _, code := p.Begin(testEndpoint(), buffer, 2, 0); code != Exhausted {
		t.Fatalf("Begin beyond packet capacity = %v, want %v", code, Exhausted)
	}
	if _, code := p.Begin(testEndpoint(), buffer, 1, 3); code != Exhausted {
		t.Fatalf("Begin beyond native quota = %v, want %v", code, Exhausted)
	}
	token, code := p.Begin(testEndpoint(), buffer, 1, 2)
	if code != OK {
		t.Fatalf("Begin() = %v, want %v", code, OK)
	}
	if _, code = p.Begin(testEndpoint(), nil, 0, 0); code != Exhausted {
		t.Fatalf(
			"Begin without a completion record = %v, want %v",
			code,
			Exhausted,
		)
	}
	if code = p.ResolveSubmit(token, true); code != OK {
		t.Fatalf("ResolveSubmit(true) = %v, want %v", code, OK)
	}
	if code = p.Record(
		token,
		Result{
			Bytes:   1,
			Status:  OK,
			Packets: []PacketResult{{Bytes: 1, Status: OK}},
		},
	); code != OK {
		t.Fatalf("Record() = %v, want %v", code, OK)
	}
	if code = p.Retire(token); code != OK {
		t.Fatalf("Retire() = %v, want %v", code, OK)
	}
	if _, code = p.Begin(testEndpoint(), nil, 0, 0); code != Exhausted {
		t.Fatalf("undrained terminal result did not retain capacity: %v", code)
	}
	if _, code = p.Take(token, nil); code != ShortBuffer {
		t.Fatalf(
			"Take with short packet destination = %v, want %v",
			code,
			ShortBuffer,
		)
	}
	if _, code = p.Peek(token); code != OK {
		t.Fatalf("short Take released the terminal record: %v", code)
	}

	packetCopy := make([]PacketResult, 1)
	completion, code := p.Take(token, packetCopy)
	if code != OK {
		t.Fatalf("Take() = %v, want %v", code, OK)
	}
	if len(completion.Result.Packets) != 1 ||
		completion.Result.Packets[0].Bytes != 1 ||
		completion.Result.Packets[0].Status != OK {
		t.Fatalf(
			"Take did not copy packet outcomes: %+v",
			completion.Result.Packets,
		)
	}
	next, code := p.Begin(testEndpoint(), buffer, 1, 2)
	if code != OK {
		t.Fatalf("Begin after handback = %v, want %v", code, OK)
	}
	if next.Slot != token.Slot || next.Generation <= token.Generation {
		t.Fatalf(
			"slot generation did not advance: old=%+v new=%+v",
			token,
			next,
		)
	}
	if code = p.ResolveSubmit(next, false); code != OK {
		t.Fatalf("reject follow-up request = %v, want %v", code, OK)
	}
}

func TestPoolPacketRangesRefillOutOfOrderWithoutOverwritingResults(
	t *testing.T,
) {
	var p Pool
	initTestPool(
		t,
		&p,
		make([]RequestSlot, 3),
		make([]CompletionRecord, 3),
		make([]PacketResult, 6),
		0,
		6,
	)
	start := func(value int) Token {
		t.Helper()
		token, code := p.Begin(testEndpoint(), make([]byte, 2), 2, 0)
		if code != OK {
			t.Fatalf("Begin() = %v, want %v", code, OK)
		}
		if code = p.ResolveSubmit(token, true); code != OK {
			t.Fatal(code)
		}
		if code = p.Record(token, Result{
			Bytes:  2,
			Status: OK,
			Packets: []PacketResult{
				{Bytes: 1, Status: OK, Cause: int64(value)},
				{Bytes: 1, Status: OK, Cause: int64(value + 1)},
			},
		}); code != OK {
			t.Fatal(code)
		}
		if code = p.Retire(token); code != OK {
			t.Fatal(code)
		}
		return token
	}
	first := start(10)
	middle := start(20)
	last := start(30)
	if p.slots[first.Slot].packetStart != 0 ||
		p.slots[middle.Slot].packetStart != 2 ||
		p.slots[last.Slot].packetStart != 4 {
		t.Fatal("initial packet ranges are not contiguous")
	}
	if code := p.Release(middle); code != OK {
		t.Fatal(code)
	}
	refill := start(40)
	if p.slots[refill.Slot].packetStart != 2 {
		t.Fatalf("middle refill range = %d", p.slots[refill.Slot].packetStart)
	}
	for _, check := range []struct {
		token Token
		want  int
	}{{first, 10}, {last, 30}} {
		completion, code := p.Peek(check.token)
		if code != OK || len(completion.Result.Packets) != 2 ||
			completion.Result.Packets[0].Cause != int64(check.want) ||
			completion.Result.Packets[1].Cause != int64(check.want+1) {
			t.Fatalf("retained result %+v code=%v", completion, code)
		}
	}
	if code := p.Release(first); code != OK {
		t.Fatal(code)
	}
	next := start(50)
	if p.slots[next.Slot].packetStart != 0 {
		t.Fatalf("front refill range = %d", p.slots[next.Slot].packetStart)
	}
}

func TestPoolNativeAndPayloadQuotasRemainReservedThroughHandback(t *testing.T) {
	var p Pool
	initTestPool(
		t,
		&p,
		make([]RequestSlot, 2),
		make([]CompletionRecord, 2),
		nil,
		1,
		4,
	)
	buffer := make([]byte, 4)
	if _, code := p.Begin(
		testEndpoint(),
		make([]byte, 5),
		0,
		0,
	); code != Exhausted {
		t.Fatalf("Begin beyond payload quota = %v, want %v", code, Exhausted)
	}
	token, code := p.Begin(testEndpoint(), buffer, 0, 1)
	if code != OK {
		t.Fatalf("Begin() = %v, want %v", code, OK)
	}
	if code = p.ResolveSubmit(token, true); code != OK {
		t.Fatalf("ResolveSubmit(true) = %v, want %v", code, OK)
	}
	if code = p.Record(
		token,
		Result{Bytes: 2, Status: ShortBuffer},
	); code != OK {
		t.Fatalf("Record() = %v, want %v", code, OK)
	}
	if code = p.Retire(token); code != OK {
		t.Fatalf("Retire() = %v, want %v", code, OK)
	}
	if _, code = p.Begin(testEndpoint(), []byte{1}, 0, 0); code != Exhausted {
		t.Fatalf(
			"terminal result released payload quota before handback: %v",
			code,
		)
	}
	if _, code = p.Begin(testEndpoint(), nil, 0, 1); code != Exhausted {
		t.Fatalf(
			"terminal result released native quota before handback: %v",
			code,
		)
	}
	if code = p.Release(token); code != OK {
		t.Fatalf("Release() = %v, want %v", code, OK)
	}
	next, code := p.Begin(testEndpoint(), []byte{1}, 0, 1)
	if code != OK {
		t.Fatalf("Begin after quota handback = %v, want %v", code, OK)
	}
	if code = p.ResolveSubmit(next, false); code != OK {
		t.Fatalf("reject follow-up submit = %v, want %v", code, OK)
	}
}

func TestPoolRejectsOverlappingSubsliceLeases(t *testing.T) {
	var p Pool
	initTestPool(
		t,
		&p,
		make([]RequestSlot, 2),
		make([]CompletionRecord, 2),
		nil,
		0,
		12,
	)
	backing := make([]byte, 12)
	first, code := p.Begin(testEndpoint(), backing[2:8], 0, 0)
	if code != OK {
		t.Fatalf("first Begin() = %v, want %v", code, OK)
	}
	if _, code = p.Begin(testEndpoint(), backing[7:10], 0, 0); code != Busy {
		t.Fatalf("overlapping subslice Begin() = %v, want %v", code, Busy)
	}
	adjacent, code := p.Begin(testEndpoint(), backing[8:10], 0, 0)
	if code != OK {
		t.Fatalf("non-overlapping adjacent lease = %v, want %v", code, OK)
	}
	if code = p.ResolveSubmit(first, false); code != OK {
		t.Fatalf("reject first submit = %v, want %v", code, OK)
	}
	if code = p.ResolveSubmit(adjacent, false); code != OK {
		t.Fatalf("reject adjacent submit = %v, want %v", code, OK)
	}
}

func TestPoolCancellationDoesNotChooseTerminalOutcome(t *testing.T) {
	var p Pool
	initTestPool(
		t,
		&p,
		make([]RequestSlot, 1),
		make([]CompletionRecord, 1),
		nil,
		0,
		2,
	)
	token, code := p.Begin(testEndpoint(), make([]byte, 2), 0, 0)
	if code != OK {
		t.Fatalf("Begin() = %v, want %v", code, OK)
	}
	if code = p.ResolveSubmit(token, true); code != OK {
		t.Fatalf("ResolveSubmit(true) = %v, want %v", code, OK)
	}
	if code = p.Cancel(token); code != OK {
		t.Fatalf("Cancel() = %v, want %v", code, OK)
	}
	if code = p.Record(token, Result{Bytes: 2, Status: OK}); code != OK {
		t.Fatalf("Record() = %v, want %v", code, OK)
	}
	if code = p.Cancel(token); code != InvalidState {
		t.Fatalf(
			"Cancel after recorded result = %v, want %v",
			code,
			InvalidState,
		)
	}
	if _, code = p.Peek(token); code != InvalidState {
		t.Fatalf(
			"record without retirement fabricated terminal result: %v",
			code,
		)
	}
	if code = p.Retire(token); code != OK {
		t.Fatalf("Retire() = %v, want %v", code, OK)
	}
	completion, code := p.Peek(token)
	if code != OK {
		t.Fatalf("Peek() = %v, want %v", code, OK)
	}
	if completion.Result.Status != OK || completion.Result.Bytes != 2 ||
		!completion.StopRequested {
		t.Fatalf("cancellation overwrote native success: %+v", completion)
	}
	if code = p.Release(token); code != OK {
		t.Fatalf("Release() = %v, want %v", code, OK)
	}
}

func TestPoolRejectedSubmissionQuarantinesContradictoryCallback(t *testing.T) {
	var p Pool
	initTestPool(
		t,
		&p,
		make([]RequestSlot, 1),
		make([]CompletionRecord, 1),
		nil,
		0,
		3,
	)
	token, code := p.Begin(testEndpoint(), make([]byte, 3), 0, 0)
	if code != OK {
		t.Fatalf("Begin() = %v, want %v", code, OK)
	}
	if code = p.Record(token, Result{Bytes: 1, Status: OK}); code != OK {
		t.Fatalf("early Record() = %v, want %v", code, OK)
	}
	if code = p.ResolveSubmit(token, false); code != AdapterFault {
		t.Fatalf("contradictory rejection = %v, want %v", code, AdapterFault)
	}
	if p.Accepting() {
		t.Fatal("native contradiction did not fail closed")
	}
	if _, code = p.Peek(token); code != InvalidState {
		t.Fatalf("rejected request fabricated a terminal result: %v", code)
	}
	if code = p.Retire(token); code != AdapterFault {
		t.Fatalf("quarantine retirement = %v, want %v", code, AdapterFault)
	}
	if _, code = p.Peek(token); code != Stale {
		t.Fatalf(
			"quarantined rejected token after retirement = %v, want %v",
			code,
			Stale,
		)
	}
}

func TestPoolStaleCallbackCannotOverwriteReusedSlot(t *testing.T) {
	var p Pool
	initTestPool(
		t,
		&p,
		make([]RequestSlot, 1),
		make([]CompletionRecord, 1),
		nil,
		0,
		2,
	)
	buffer := make([]byte, 2)
	old, code := p.Begin(testEndpoint(), buffer, 0, 0)
	if code != OK {
		t.Fatalf("first Begin() = %v, want %v", code, OK)
	}
	if code = p.ResolveSubmit(old, false); code != OK {
		t.Fatalf("reject old submit = %v, want %v", code, OK)
	}
	current, code := p.Begin(testEndpoint(), buffer, 0, 0)
	if code != OK {
		t.Fatalf("second Begin() = %v, want %v", code, OK)
	}
	if code = p.Record(
		old,
		Result{Bytes: 0, Status: Malformed},
	); code != Stale {
		t.Fatalf("old callback = %v, want %v", code, Stale)
	}
	if code = p.ResolveSubmit(current, true); code != OK {
		t.Fatalf("ResolveSubmit(current) = %v, want %v", code, OK)
	}
	if code = p.Record(current, Result{Bytes: 1, Status: OK}); code != OK {
		t.Fatalf("Record(current) = %v, want %v", code, OK)
	}
	if code = p.Retire(current); code != OK {
		t.Fatalf("Retire(current) = %v, want %v", code, OK)
	}
	completion, code := p.Peek(current)
	if code != OK || completion.Result.Status != OK ||
		completion.Result.Bytes != 1 {
		t.Fatalf(
			"current request was overwritten: completion=%+v code=%v",
			completion,
			code,
		)
	}
	if code = p.Release(current); code != OK {
		t.Fatalf("Release(current) = %v, want %v", code, OK)
	}
}

func TestPoolTeardownStopsAdmissionWithoutFakingCompletion(t *testing.T) {
	var p Pool
	initTestPool(
		t,
		&p,
		make([]RequestSlot, 1),
		make([]CompletionRecord, 1),
		nil,
		1,
		4,
	)
	buffer := make([]byte, 4)
	token, code := p.Begin(testEndpoint(), buffer, 0, 1)
	if code != OK {
		t.Fatalf("Begin() = %v, want %v", code, OK)
	}
	if code = p.ResolveSubmit(token, true); code != OK {
		t.Fatalf("ResolveSubmit(true) = %v, want %v", code, OK)
	}
	p.StopAccepting()
	if p.Accepting() {
		t.Fatal("StopAccepting left admission open")
	}
	if _, code = p.Begin(testEndpoint(), nil, 0, 0); code != InvalidState {
		t.Fatalf("Begin after stop = %v, want %v", code, InvalidState)
	}
	if code = p.Retire(token); code != OK {
		t.Fatalf("Retire() = %v, want %v", code, OK)
	}
	if _, code = p.Peek(token); code != InvalidState {
		t.Fatalf("teardown/retirement faked a terminal result: %v", code)
	}
	if code = p.Record(
		token,
		Result{Bytes: 2, Status: ShortBuffer, Cause: -110},
	); code != OK {
		t.Fatalf("Record() = %v, want %v", code, OK)
	}
	completion, code := p.Peek(token)
	if code != OK || completion.Result.Bytes != 2 ||
		completion.Result.Cause != -110 ||
		&completion.Buffer[0] != &buffer[0] {
		t.Fatalf(
			"teardown lost retained lease/result: completion=%+v code=%v",
			completion,
			code,
		)
	}
	if code = p.Release(token); code != OK {
		t.Fatalf("Release() = %v, want %v", code, OK)
	}
}

func TestPoolInitRejectsLiveWorkAndKeepsOldTokensStale(t *testing.T) {
	var p Pool
	initTestPool(
		t,
		&p,
		make([]RequestSlot, 1),
		make([]CompletionRecord, 1),
		nil,
		0,
		1,
	)
	old, code := p.Begin(testEndpoint(), make([]byte, 1), 0, 0)
	if code != OK {
		t.Fatalf("Begin() = %v, want %v", code, OK)
	}
	if code = p.Init(
		make([]RequestSlot, 1),
		make([]CompletionRecord, 1),
		nil,
		0,
		1,
	); code != Busy {
		t.Fatalf("Init with live request = %v, want %v", code, Busy)
	}
	if code = p.ResolveSubmit(old, false); code != OK {
		t.Fatalf("reject old submit = %v, want %v", code, OK)
	}
	if code = p.Init(
		make([]RequestSlot, 1),
		make([]CompletionRecord, 1),
		nil,
		0,
		1,
	); code != OK {
		t.Fatalf("clean reinit = %v, want %v", code, OK)
	}
	current, code := p.Begin(testEndpoint(), make([]byte, 1), 0, 0)
	if code != OK {
		t.Fatalf("Begin after reinit = %v, want %v", code, OK)
	}
	if current.Generation <= old.Generation {
		t.Fatalf(
			"reinit reused a generation: old=%+v current=%+v",
			old,
			current,
		)
	}
	if code = p.Record(old, Result{Status: Malformed}); code != Stale {
		t.Fatalf("old callback after reinit = %v, want %v", code, Stale)
	}
	if code = p.ResolveSubmit(current, false); code != OK {
		t.Fatalf("reject request after stale callback = %v, want %v", code, OK)
	}
}

func TestPoolInitPreservesGenerationAcrossZeroSlotPool(t *testing.T) {
	var p Pool
	initTestPool(
		t,
		&p,
		make([]RequestSlot, 1),
		make([]CompletionRecord, 1),
		nil,
		0,
		1,
	)
	old, code := p.Begin(testEndpoint(), make([]byte, 1), 0, 0)
	if code != OK {
		t.Fatalf("Begin() = %v, want %v", code, OK)
	}
	if code = p.ResolveSubmit(old, false); code != OK {
		t.Fatalf("ResolveSubmit() = %v, want %v", code, OK)
	}
	if code = p.Init(nil, nil, nil, 0, 0); code != OK {
		t.Fatalf("zero-slot Init() = %v, want %v", code, OK)
	}
	if code = p.Init(
		make([]RequestSlot, 1),
		make([]CompletionRecord, 1),
		nil,
		0,
		1,
	); code != OK {
		t.Fatalf("one-slot Init() = %v, want %v", code, OK)
	}
	current, code := p.Begin(testEndpoint(), make([]byte, 1), 0, 0)
	if code != OK || current.Generation <= old.Generation {
		t.Fatalf("generation after zero-slot init: old=%+v new=%+v code=%v",
			old, current, code)
	}
}

func TestPoolSteadyStateCallsDoNotAllocate(t *testing.T) {
	var p Pool
	if code := p.Init(
		make([]RequestSlot, 1),
		make([]CompletionRecord, 1),
		nil,
		0,
		1,
	); code != OK {
		t.Fatalf("Init() = %v, want %v", code, OK)
	}
	buffer := []byte{0}
	allocs := testing.AllocsPerRun(1000, func() {
		token, code := p.Begin(testEndpoint(), buffer, 0, 0)
		if code != OK {
			panic("Begin failed")
		}
		if p.ResolveSubmit(token, true) != OK ||
			p.Record(token, Result{Bytes: 1, Status: OK}) != OK ||
			p.Retire(token) != OK {
			panic("transfer lifecycle failed")
		}
		if _, code = p.Take(token, nil); code != OK {
			panic("Take failed")
		}
	})
	if allocs != 0 {
		t.Fatalf(
			"steady-state transfer lifecycle allocated %v times per run",
			allocs,
		)
	}
}
