//go:build linux && (amd64 || arm64)

package linux

import (
	"bytes"
	"syscall"
	"testing"
	"unsafe"

	"github.com/ardnew/softusb/host"
	"github.com/ardnew/softusb/usb"
)

func testSession(t *testing.T, iso bool) (*Session, usb.EndpointID) {
	t.Helper()
	h, err := NewHost(1)
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte{
		9,
		2,
		25,
		0,
		1,
		1,
		0,
		0x80,
		50,
		9,
		4,
		0,
		0,
		1,
		0xff,
		0,
		0,
		0,
		7,
		5,
		0x81,
		2,
		64,
		0,
		0,
	}
	alternate := uint8(0)
	if iso {
		raw = []byte{
			9,
			2,
			34,
			0,
			1,
			1,
			0,
			0x80,
			50,
			9,
			4,
			0,
			0,
			0,
			0xff,
			0,
			0,
			0,
			9,
			4,
			0,
			1,
			1,
			0xff,
			0,
			0,
			0,
			7,
			5,
			0x81,
			1,
			64,
			0,
			1,
		}
		alternate = 1
	}
	view, c := usb.ParseConfig(raw, usb.Full)
	if c != usb.OK {
		t.Fatal(c)
	}
	id, c := h.state.Attach(1, 7, usb.Full)
	if c != usb.OK {
		t.Fatal(c)
	}
	if c = h.state.ObserveConfiguration(id, 1); c != usb.OK {
		t.Fatal(c)
	}
	claim, c := h.state.ObserveClaim(id, view, 0, alternate)
	if c != usb.OK {
		t.Fatal(c)
	}
	ep, c := h.state.Bind(claim, view, 0x81)
	if c != usb.OK {
		t.Fatal(c)
	}
	desc, c := h.state.EndpointDescriptor(ep)
	if c != usb.OK {
		t.Fatal(c)
	}
	limits := Limits{Requests: 2, TransferBytes: 64, IsoPackets: 4}
	s := &Session{
		host:          h,
		attachment:    id,
		configuration: view,
		limits:        limits,
		fd:            -1,
		epoll:         -1,
		stride:        256,
		payloadOffset: 104,
		requests:      make([]nativeRequest, 2),
		packetResults: make([]usb.PacketResult, 4),
	}
	s.arena, err = syscall.Mmap(
		-1,
		0,
		s.stride*2+8,
		syscall.PROT_READ|syscall.PROT_WRITE,
		syscall.MAP_PRIVATE|syscall.MAP_ANON,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s.arena != nil {
			if err := syscall.Munmap(s.arena); err != nil {
				t.Errorf("Munmap test arena: %v", err)
			} else {
				s.arena = nil
			}
		}
		if s.fd >= 0 {
			fd := s.fd
			s.fd = -1
			if err := syscall.Close(fd); err != nil {
				t.Errorf("Close test fd: %v", err)
			}
		}
	})
	if c = s.pool.Init(
		make([]usb.RequestSlot, 2),
		make([]usb.CompletionRecord, 2),
		make([]usb.PacketResult, 8),
		2,
		128,
	); c != usb.OK {
		t.Fatal(c)
	}
	s.claims[0] = claimedInterface{true, claim, alternate}
	s.endpoints[17] = endpoint{ep, claim, desc, 0}
	s.Runtime = host.Runtime{State: &h.state, Pool: &s.pool, Driver: s}
	s.ioctl = func(_ int, op uintptr, _ unsafe.Pointer) (uintptr, syscall.Errno) {
		if op == ioctlReap {
			return 0, syscall.EAGAIN
		}
		return 0, 0
	}
	return s, ep
}

func deliver(s *Session, slots ...int) {
	prior := s.ioctl
	index := 0
	s.ioctl = func(fd int, op uintptr, arg unsafe.Pointer) (uintptr, syscall.Errno) {
		if op != ioctlReap {
			return prior(fd, op, arg)
		}
		if index == len(slots) {
			return 0, syscall.EAGAIN
		}
		*(*uintptr)(arg) = uintptr(unsafe.Pointer(s.urb(slots[index])))
		index++
		return 0, 0
	}
}

func TestDiscardPreservesLeaseAndRacingSuccess(t *testing.T) {
	s, ep := testSession(t, false)
	buffer := []byte{9, 9, 9, 9}
	token, c := s.Runtime.Submit(ep, buffer, 0)
	if c != usb.OK {
		t.Fatal(c)
	}
	s.ioctl = func(_ int, op uintptr, _ unsafe.Pointer) (uintptr, syscall.Errno) {
		if op == ioctlDiscard {
			return 0, syscall.EINVAL
		}
		return 0, syscall.EAGAIN
	}
	if c = s.CancelRequest(token); c != usb.OK {
		t.Fatal(c)
	}
	if _, c = s.pool.Peek(token); c != usb.InvalidState {
		t.Fatalf("discard published a result: %v", c)
	}
	if _, c = s.Runtime.Submit(ep, buffer[:2], 0); c != usb.Busy {
		t.Fatalf("discard returned an active lease: %v", c)
	}
	if !bytes.Equal(buffer, []byte{9, 9, 9, 9}) {
		t.Fatal("data changed before reap")
	}
	copy(s.payload(int(token.Slot)), []byte{1, 2, 3})
	s.urb(int(token.Slot)).Actual = 3
	deliver(s, int(token.Slot))
	if n, err := s.Poll(); err != nil || n != 1 {
		t.Fatalf("reap: %d %v", n, err)
	}
	completion, c := s.pool.Peek(token)
	if c != usb.OK || completion.Result.Status != usb.OK ||
		completion.Result.Bytes != 3 ||
		!completion.StopRequested {
		t.Fatalf("lost native success after cancel: %+v %v", completion, c)
	}
	if !bytes.Equal(completion.Buffer, []byte{1, 2, 3, 9}) {
		t.Fatalf("copyback: %v", completion.Buffer)
	}
	if _, c = s.Runtime.Submit(ep, buffer, 0); c != usb.Busy {
		t.Fatalf("unconsumed completion lost its lease: %v", c)
	}
	if c = s.pool.Release(token); c != usb.OK {
		t.Fatal(c)
	}
	if _, c = s.pool.Peek(token); c != usb.Stale {
		t.Fatalf("released generation is live: %v", c)
	}
}

func TestIsoShortPacketPreservesRequestedOffsets(t *testing.T) {
	s, ep := testSession(t, true)
	buffer := bytes.Repeat([]byte{0xee}, 8)
	token, c := s.SubmitIso(ep, buffer, []uint32{4, 4})
	if c != usb.OK {
		t.Fatal(c)
	}
	slot := int(token.Slot)
	copy(s.payload(slot), []byte{1, 2, 0xaa, 0xbb, 3, 4, 5, 6})
	frames := s.frames(slot, 2)
	frames[0].Actual = 2
	frames[1].Actual = 4
	frames[1].Status = -int32(syscall.EILSEQ)
	s.urb(slot).Actual = 6
	deliver(s, slot)
	if _, err := s.Poll(); err != nil {
		t.Fatal(err)
	}
	completion, c := s.pool.Peek(token)
	if c != usb.OK {
		t.Fatal(c)
	}
	if !bytes.Equal(completion.Buffer, []byte{1, 2, 0xee, 0xee, 3, 4, 5, 6}) {
		t.Fatalf("iso packet offsets were compacted: %v", completion.Buffer)
	}
	if completion.Result.Bytes != 6 || len(completion.Result.Packets) != 2 ||
		completion.Result.Packets[0].Bytes != 2 ||
		completion.Result.Packets[1].Bytes != 4 ||
		completion.Result.Packets[1].Cause != -int64(syscall.EILSEQ) {
		t.Fatalf("packet outcomes lost: %+v", completion.Result)
	}
	var packets [2]usb.PacketResult
	if _, c = s.pool.Take(token, packets[:1]); c != usb.ShortBuffer {
		t.Fatalf("short Take released packet lease: %v", c)
	}
	taken, c := s.pool.Take(token, packets[:])
	if c != usb.OK || taken.Result.Packets[1].Status != usb.IOFailure {
		t.Fatalf("packet handback: %+v %v", taken, c)
	}
}

func TestCloseDrainsBeforeUnmappingAndRetainsResults(t *testing.T) {
	s, ep := testSession(t, false)
	var err error
	s.fd, err = syscall.Open("/dev/null", syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	token, c := s.Runtime.Submit(ep, make([]byte, 8), 0)
	if c != usb.OK {
		t.Fatal(c)
	}
	s.ioctl = func(_ int, op uintptr, _ unsafe.Pointer) (uintptr, syscall.Errno) {
		if op == ioctlDiscard {
			s.urb(int(token.Slot)).Status = -int32(syscall.ENOENT)
			s.urb(int(token.Slot)).Actual = 2
			copy(s.payload(int(token.Slot)), []byte{7, 8})
			return 0, 0
		}
		return 0, syscall.EAGAIN
	}
	deliver(s, int(token.Slot))
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	completion, c := s.pool.Peek(token)
	if c != usb.OK || completion.Result.Status != usb.Cancelled ||
		completion.Result.Bytes != 2 ||
		!bytes.Equal(completion.Buffer[:2], []byte{7, 8}) {
		t.Fatalf("close lost retained partial result: %+v %v", completion, c)
	}
	if !s.closed || s.arena != nil || s.pending != 0 {
		t.Fatal("close did not finish native retirement")
	}
	if _, c = s.host.state.EndpointDescriptor(ep); c != usb.Stale {
		t.Fatalf("closed endpoint still authoritative: %v", c)
	}
	if c = s.pool.Release(token); c != usb.OK {
		t.Fatal(c)
	}
}

func TestCloseRetainsArenaWhenDetachFails(t *testing.T) {
	s, _ := testSession(t, false)
	if code := s.host.state.Detach(s.attachment); code != usb.OK {
		t.Fatal(code)
	}
	if err := s.Close(); err != usb.Stale {
		t.Fatalf("Close error = %v, want %v", err, usb.Stale)
	}
	if s.closed || s.arena == nil {
		t.Fatal("failed detach released native storage")
	}
}

func TestControlCannotImplicitlyClaimOrChangeState(t *testing.T) {
	s, _ := testSession(t, false)
	s.claims[0] = claimedInterface{}
	for _, setup := range []usb.Setup{
		{RequestType: 0xa1, Request: 1, Index: 0, Length: 1},
		{RequestType: 0x00, Request: 9, Value: 1},
		{RequestType: 0x01, Request: 11, Value: 1, Index: 0},
	} {
		_, c := s.SubmitControl(setup, make([]byte, int(setup.Length)))
		if c != usb.InvalidState && c != usb.Unsupported {
			t.Fatalf("unsafe control admitted: %+v %v", setup, c)
		}
	}
	if s.pending != 0 {
		t.Fatal("rejected control acquired a native lease")
	}
	token, c := s.SubmitControl(
		usb.Setup{RequestType: 0x80, Request: 6, Value: 0x100, Length: 18},
		make([]byte, 18),
	)
	if c != usb.OK {
		t.Fatalf("unclaimed device descriptor read rejected: %v", c)
	}
	// A rejected state-changing command must not stop valid device reads.
	s.urb(int(token.Slot)).Actual = 0
	deliver(s, int(token.Slot))
	if _, err := s.Poll(); err != nil {
		t.Fatal(err)
	}
	completion, c := s.pool.Peek(token)
	if c != usb.OK || completion.Result.Status != usb.OK {
		t.Fatalf("descriptor read: %+v %v", completion, c)
	}
}

func TestRemovalDrainsNativeOutcomesBeforeInvalidation(t *testing.T) {
	s, ep := testSession(t, false)
	first, c := s.Runtime.Submit(ep, make([]byte, 4), 0)
	if c != usb.OK {
		t.Fatal(c)
	}
	second, c := s.Runtime.Submit(ep, make([]byte, 4), 0)
	if c != usb.OK {
		t.Fatal(c)
	}
	for _, token := range []usb.Token{first, second} {
		s.urb(int(token.Slot)).Status = -int32(syscall.ENODEV)
		s.urb(int(token.Slot)).Actual = 1
		s.payload(int(token.Slot))[0] = byte(token.Slot + 1)
	}
	index := 0
	s.ioctl = func(_ int, operation uintptr, arg unsafe.Pointer) (uintptr, syscall.Errno) {
		if operation != ioctlReap {
			return 0, 0
		}
		if index == 2 {
			return 0, syscall.ENODEV
		}
		if c := s.host.state.ValidateEndpoint(ep); c != usb.OK {
			t.Fatalf("state invalidated before native drain: %v", c)
		}
		token := []usb.Token{second, first}[index]
		*(*uintptr)(arg) = uintptr(unsafe.Pointer(s.urb(int(token.Slot))))
		index++
		return 0, 0
	}
	if n, err := s.Poll(); n != 2 || err != usb.Disconnected {
		t.Fatalf("disconnect drain: %d %v", n, err)
	}
	for _, token := range []usb.Token{first, second} {
		completion, c := s.pool.Peek(token)
		if c != usb.OK || completion.Result.Status != usb.Disconnected ||
			completion.Result.Bytes != 1 ||
			completion.Buffer[0] != byte(token.Slot+1) {
			t.Fatalf("lost native removal outcome: %+v %v", completion, c)
		}
	}
	if s.pending != 0 {
		t.Fatal("unretired native requests after disconnect")
	}
	if _, c := s.Runtime.Submit(ep, make([]byte, 1), 0); c != usb.Stale {
		t.Fatalf("removed endpoint remains live: %v", c)
	}
}
func TestPollENODEVDrainsPendingURBsBeforeRemovingEpollFD(t *testing.T) {
	s, ep := testSession(t, false)
	var pipe [2]int
	if err := syscall.Pipe2(pipe[:], syscall.O_CLOEXEC|syscall.O_NONBLOCK); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if pipe[1] >= 0 {
			_ = syscall.Close(pipe[1])
		}
	})
	s.fd = pipe[0]
	s.epoll, _ = syscall.EpollCreate1(syscall.EPOLL_CLOEXEC)
	if s.epoll < 0 {
		t.Fatal("EpollCreate1 failed")
	}
	t.Cleanup(func() {
		if s.epoll >= 0 {
			_ = syscall.Close(s.epoll)
			s.epoll = -1
		}
	})
	var event syscall.EpollEvent
	event.Events = syscall.EPOLLIN
	if err := syscall.EpollCtl(s.epoll, syscall.EPOLL_CTL_ADD, s.fd, &event); err != nil {
		t.Fatal(err)
	}
	token, c := s.Runtime.Submit(ep, make([]byte, 4), 0)
	if c != usb.OK {
		t.Fatal(c)
	}
	s.urb(int(token.Slot)).Status = 0
	s.urb(int(token.Slot)).Actual = 1
	s.payload(int(token.Slot))[0] = 7
	reap := 0
	s.ioctl = func(_ int, operation uintptr, arg unsafe.Pointer) (uintptr, syscall.Errno) {
		if operation != ioctlReap {
			return 0, 0
		}
		reap++
		if reap == 1 {
			return 0, syscall.ENODEV
		}
		if reap == 2 {
			*(*uintptr)(arg) = uintptr(unsafe.Pointer(s.urb(int(token.Slot))))
			return 0, 0
		}
		return 0, syscall.EAGAIN
	}
	if n, err := s.Poll(); n != 0 || err != nil {
		t.Fatalf("ENODEV with outstanding URB: %d %v", n, err)
	}
	if s.pending != 1 || !s.disconnected || !s.detached {
		t.Fatalf("ENODEV state: pending=%d disconnected=%v detached=%v",
			s.pending, s.disconnected, s.detached)
	}
	if err := syscall.EpollCtl(s.epoll, syscall.EPOLL_CTL_MOD, s.fd, &event); err != nil {
		t.Fatalf("epoll registration removed before retirement: %v", err)
	}
	if _, c := s.Runtime.Submit(ep, make([]byte, 1), 0); c == usb.OK {
		t.Fatal("submission accepted after ENODEV")
	}
	if n, err := s.Poll(); n != 1 || err != usb.Disconnected {
		t.Fatalf("final native retirement: %d %v", n, err)
	}
	if s.pending != 0 {
		t.Fatalf("pending after final reap = %d", s.pending)
	}
	if err := syscall.EpollCtl(s.epoll, syscall.EPOLL_CTL_MOD, s.fd, &event); err != syscall.ENOENT {
		t.Fatalf("epoll registration remains after drain: %v", err)
	}
	completion, c := s.pool.Peek(token)
	if c != usb.OK || completion.Result.Bytes != 1 || completion.Buffer[0] != 7 {
		t.Fatalf("lost drained completion: %+v %v", completion, c)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}
