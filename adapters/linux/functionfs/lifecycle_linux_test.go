//go:build linux && (amd64 || arm64 || arm)

package functionfs

import (
	"bytes"
	"errors"
	"os"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/ardnew/softusb/device"
	"github.com/ardnew/softusb/usb"
)

func nativeSession(t *testing.T, fd int) *Session {
	t.Helper()
	owned, e := syscall.Dup(fd)
	if e != nil {
		t.Fatal(e)
	}
	syscall.CloseOnExec(owned)
	q, e := newAIO(2, 64)
	if e != nil {
		if q != nil {
			t.Cleanup(func() {
				if cleanupErr := q.destroy(); cleanupErr != nil {
					t.Error(errors.Join(e, cleanupErr))
				}
			})
		}
		t.Fatal(e)
	}
	image, c := Compile(DescriptorSet{FullSpeed: testConfig(0xff, 0, 2, 1)})
	if c != usb.OK {
		t.Fatal(c)
	}
	s := &Session{
		image:       image,
		queue:       q,
		ep0:         -1,
		epoll:       -1,
		requests:    make([]request, 2),
		scratch:     make([]byte, 8),
		maxTransfer: 64,
		attachment:  usb.AttachmentID{Generation: 1},
		epoch:       1,
		enabled:     true,
		read:        func(int, []byte) (int, error) { return 0, syscall.EAGAIN },
	}
	id := usb.EndpointID{Attachment: s.attachment, Epoch: 1, Address: 1}
	s.endpoints = []endpoint{
		{
			fd:   owned,
			info: Endpoint{ID: id, Descriptor: image.Endpoints[0].FullSpeed},
		},
	}
	if c = s.pool.Init(
		make([]usb.RequestSlot, 2),
		make([]usb.CompletionRecord, 2),
		nil,
		2,
		128,
	); c != usb.OK {
		t.Fatal(c)
	}
	t.Cleanup(func() {
		if !s.closed {
			if e := s.Close(); e != nil {
				t.Error(e)
			}
		}
	})
	return s
}

func TestNativeAIORejectsArenaOverflow(t *testing.T) {
	// The unrounded payload fits, but the aligned buffers and records exceed 4
	// GiB.
	q, err := newAIO(256, 1<<24-65)
	if q != nil {
		t.Error(
			errors.Join(
				errors.New("oversized AIO arena allocated"),
				q.destroy(),
			),
		)
	}
	if !errors.Is(err, syscall.EINVAL) {
		t.Fatalf("oversized AIO arena: got %v, want EINVAL", err)
	}
}

func TestNativeAIOCancellationRaceRetainsBytesAndLeaseAfterClose(t *testing.T) {
	f, e := os.CreateTemp(t.TempDir(), "payload")
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, e = f.Write([]byte("hello")); e != nil {
		t.Fatal(e)
	}
	s := nativeSession(t, int(f.Fd()))
	buffer := bytes.Repeat([]byte{0xcc}, 64)
	token, c := s.Submit(s.endpoints[0].info.ID, buffer)
	if c != usb.OK {
		t.Fatal(c, s.LastNativeError())
	}
	if _, c = s.pool.Peek(token); c == usb.OK {
		t.Fatalf("result visible before native reap: %v", c)
	}
	if e = s.CancelRequest(token); e != nil {
		t.Fatal(e)
	}
	for {
		if _, e = s.Poll(); e != nil {
			t.Fatal(e)
		}
		if _, c = s.pool.Peek(token); c == usb.OK {
			break
		}
		if e = s.queue.wait(); e != nil {
			t.Fatal(e)
		}
	}
	result, c := s.pool.Peek(token)
	if c != usb.OK || !result.StopRequested {
		t.Fatalf("stop intent lost: %+v %v", result, c)
	}
	if result.Result.Status == usb.OK {
		if result.Result.Bytes != 5 || string(result.Buffer[:5]) != "hello" ||
			!bytes.Equal(result.Buffer[5:], bytes.Repeat([]byte{0xcc}, 59)) {
			t.Fatalf(
				"short native copyback changed padding: %+v %x",
				result.Result,
				result.Buffer,
			)
		}
	} else if result.Result.Status != usb.Cancelled {
		t.Fatalf("unexpected native outcome: %+v", result.Result)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	retained, c := s.pool.Peek(token)
	if c != usb.OK || retained.Result.Bytes != result.Result.Bytes ||
		retained.Result.Status != result.Result.Status ||
		retained.Result.Cause != result.Result.Cause ||
		!retained.StopRequested ||
		!bytes.Equal(retained.Buffer, result.Buffer) {
		t.Fatalf("close lost result: %+v %v", retained, c)
	}
	if c = s.pool.Release(token); c != usb.OK {
		t.Fatal(c)
	}
}

func TestEnableWithoutBindAndReenableInvalidateEndpointEpoch(t *testing.T) {
	f, e := os.CreateTemp(t.TempDir(), "payload")
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
	s := nativeSession(t, int(f.Fd()))
	s.enabled = false
	s.epoch = 0
	s.ioctl = func(fd int, op, arg uintptr) (uintptr, syscall.Errno) {
		if op == interfaceRevmap {
			if arg == 3 {
				return 0, 0
			}
			return 0, syscall.EDOM
		}
		copy(s.queue.descriptor, []byte{7, 5, 2, 2, 64, 0, 0, 0, 0})
		return 0, 0
	}
	if e = s.applyEvent(Enable); e != nil {
		t.Fatal(e)
	}
	old := s.endpoints[0].info
	if !s.enabled || !s.bound || old.NativeInterface != 3 ||
		old.Descriptor.Address != 2 {
		t.Fatalf("native mapping not refreshed: %+v", old)
	}
	if e = s.applyEvent(Enable); e != nil {
		t.Fatal(e)
	}
	if _, c := s.Submit(old.ID, make([]byte, 64)); c != usb.Stale {
		t.Fatalf("accepted old endpoint epoch: %v", c)
	}
	if e = s.applyEvent(Unbind); e != nil {
		t.Fatal(e)
	}
	if _, c := s.Submit(
		s.endpoints[0].info.ID,
		make([]byte, 64),
	); c != usb.InvalidState {
		t.Fatalf("submitted after unbind: %v", c)
	}
}
func TestEnableRefreshSupersededErrorsCanRecover(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "payload")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s := nativeSession(t, int(f.Fd()))
	s.enabled = false
	for _, errno := range []syscall.Errno{
		syscall.ENODEV,
		syscall.EAGAIN,
		syscall.ESHUTDOWN,
	} {
		s.ioctl = func(fd int, op, arg uintptr) (uintptr, syscall.Errno) {
			if op == interfaceRevmap {
				return 0, errno
			}
			return 0, 0
		}
		if err := s.applyEvent(Enable); err != nil {
			t.Fatalf("Enable with refresh %v: %v", errno, err)
		}
		if s.enabled || s.faulted || s.LastNativeError() != nil {
			t.Fatalf("refresh %v faulted session: enabled=%v faulted=%v err=%v",
				errno, s.enabled, s.faulted, s.LastNativeError())
		}
		s.ioctl = func(fd int, op, arg uintptr) (uintptr, syscall.Errno) {
			if op == interfaceRevmap {
				if arg == 3 {
					return 0, 0
				}
				return 0, syscall.EDOM
			}
			copy(s.queue.descriptor, []byte{7, 5, 2, 2, 64, 0, 0, 0, 0})
			return 0, 0
		}
		if err := s.applyEvent(Disable); err != nil {
			t.Fatalf("Disable after %v: %v", errno, err)
		}
		if err := s.applyEvent(Enable); err != nil {
			t.Fatalf("Enable recovery after %v: %v", errno, err)
		}
		if !s.enabled || s.faulted {
			t.Fatalf("session did not recover after %v", errno)
		}
		s.enabled = false
	}
	if err := s.applyEvent(Unbind); err != nil {
		t.Fatalf("Unbind after recovery cases: %v", err)
	}
}

func TestOutSubmissionRejectsUnalignedNativePacketBeforeBorrow(t *testing.T) {
	f, e := os.CreateTemp(t.TempDir(), "payload")
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
	s := nativeSession(t, int(f.Fd()))
	buffer := make([]byte, 63)
	if _, c := s.Submit(s.endpoints[0].info.ID, buffer); c != usb.Unsupported {
		t.Fatal(c)
	}
	// Rejected submission must not keep the overlapping caller buffer borrowed.
	if token, c := s.pool.Begin(
		s.endpoints[0].info.ID,
		buffer,
		0,
		1,
	); c != usb.OK {
		t.Fatal(c)
	} else if c = s.pool.ResolveSubmit(
		token,
		false,
	); c != usb.OK {
		t.Fatal(c)
	}
}

type controlHandler struct {
	kind       device.ReplyKind
	calls, out int
	data       []byte
}

func (h *controlHandler) Control(
	_ usb.Setup,
	_ []byte,
) (device.Reply, usb.Code) {
	h.calls++
	return device.Reply{Kind: h.kind, Data: h.data}, usb.OK
}

func (h *controlHandler) ReceivedOUT(_ usb.Setup, data []byte) {
	h.out++
	h.data = append(h.data[:0], data...)
}

func controlSession(setup usb.Setup) *Session {
	return &Session{
		image:   &Image{Interfaces: 1},
		pending: true,
		setup:   setup,
		scratch: make([]byte, 8),
	}
}

func TestNoDataOUTUsesNativeReadAndDoesNotRepeatAppliedAction(t *testing.T) {
	s := controlSession(usb.Setup{RequestType: 0x41, Request: 1})
	h := &controlHandler{kind: device.NoData}
	reads := 0
	s.read = func(_ int, p []byte) (int, error) {
		reads++
		if len(p) != 0 {
			t.Fatal("no-data request used payload")
		}
		return 0, syscall.EAGAIN
	}
	s.write = func(int, []byte) (int, error) { t.Fatal("wrong-direction write would stall"); return 0, nil }
	s.probe = func() (bool, error) { return true, nil }
	if _, e := s.Service(h); !errors.Is(e, syscall.EAGAIN) {
		t.Fatal(e)
	}
	if _, e := s.NextEvent(); e != usb.Busy {
		t.Fatal("event read consumed pending control data", e)
	}
	if _, e := s.Service(h); e != usb.Busy || h.calls != 1 || reads != 1 {
		t.Fatalf(
			"applied action repeated: %v calls=%d reads=%d",
			e,
			h.calls,
			reads,
		)
	}
}

func TestShortControlOUTReportsActualPayloadWithoutVetoOrScratchLeak(
	t *testing.T,
) {
	s := controlSession(usb.Setup{RequestType: 0x41, Request: 1, Length: 8})
	h := &controlHandler{kind: device.DataOUT}
	s.read = func(_ int, p []byte) (int, error) { copy(p, []byte{1, 2, 99, 99, 99, 99, 99, 99}); return 2, nil }
	result, e := s.Service(h)
	if e != nil || result.Rejected || result.Bytes != 2 || h.out != 1 ||
		!bytes.Equal(h.data, []byte{1, 2}) {
		t.Fatalf("short OUT result: %+v %v %+v", result, e, h)
	}
	if !bytes.Equal(s.scratch[2:], make([]byte, 6)) {
		t.Fatalf("unreported native bytes escaped: %x", s.scratch)
	}
}

func TestReplacedSetupDoesNotFabricateAcknowledgmentOrPayloadDelivery(
	t *testing.T,
) {
	s := controlSession(usb.Setup{RequestType: 0x41, Length: 8})
	h := &controlHandler{kind: device.DataOUT}
	s.read = func(int, []byte) (int, error) { return 0, syscall.EIDRM }
	result, e := s.Service(h)
	if !errors.Is(e, syscall.EIDRM) || result.Rejected || result.Bytes != 0 ||
		h.out != 0 ||
		s.pending {
		t.Fatalf("replaced setup: %+v %v", result, e)
	}
}

func TestControlErrorRetainsProbeFailure(t *testing.T) {
	s := controlSession(usb.Setup{})
	probeErr := syscall.EBUSY
	s.probe = func() (bool, error) { return false, probeErr }
	err := s.controlError(syscall.EIO)
	if !errors.Is(err, syscall.EIO) || !errors.Is(err, probeErr) ||
		!errors.Is(s.LastNativeError(), syscall.EIO) ||
		!errors.Is(s.LastNativeError(), probeErr) || !s.pending || !s.faulted {
		t.Fatalf("control failure lost: err=%v native=%v pending=%v faulted=%v",
			err, s.LastNativeError(), s.pending, s.faulted)
	}
}

func TestFailedOpenCloseReleasesRetainedQueue(t *testing.T) {
	memory, err := syscall.Mmap(
		-1,
		0,
		4096,
		syscall.PROT_READ|syscall.PROT_WRITE,
		syscall.MAP_PRIVATE|syscall.MAP_ANON,
	)
	if err != nil {
		t.Fatal(err)
	}
	q := &aioQueue{memory: memory, eventFD: -1, waitFD: -1}
	s := &Session{queue: q, ep0: -1, epoll: -1, openFailed: true}
	t.Cleanup(func() {
		if q.memory != nil {
			if err := q.destroy(); err != nil {
				t.Error(err)
			}
		}
	})
	if err := s.Close(); err != nil || !s.closed || s.queue != nil {
		t.Fatalf("failed-open cleanup: err=%v closed=%v queue=%p",
			err, s.closed, s.queue)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("repeated failed-open close: %v", err)
	}
}

func TestEndpointRecipientIsRejectedBeforeApplicationAction(t *testing.T) {
	s := controlSession(usb.Setup{RequestType: 0x42, Index: 1})
	h := &controlHandler{kind: device.NoData}
	s.write = func(int, []byte) (int, error) { return 0, syscall.EL2HLT }
	result, e := s.Service(h)
	if e != nil || !result.Rejected || h.calls != 0 {
		t.Fatalf(
			"ambiguous endpoint recipient reached handler: %+v %v calls=%d",
			result,
			e,
			h.calls,
		)
	}
}

func TestCloseRefusesBoundFunction(t *testing.T) {
	s := &Session{
		bound: true,
		read:  func(int, []byte) (int, error) { return 0, syscall.EAGAIN },
	}
	if e := s.Close(); e != usb.Busy || s.closed {
		t.Fatal(e)
	}
}

func TestPollThenNativeCompletionRemainsWakeable(t *testing.T) {
	f, e := os.CreateTemp(t.TempDir(), "payload")
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, e = f.Write([]byte("wake")); e != nil {
		t.Fatal(e)
	}
	s := nativeSession(t, int(f.Fd()))
	if n, e := s.Poll(); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	token, c := s.Submit(s.endpoints[0].info.ID, make([]byte, 64))
	if c != usb.OK {
		t.Fatal(c)
	}
	// A bounded epoll wait proves the real native eventfd is signalled.
	events := make([]syscall.EpollEvent, 1)
	n, e := syscall.EpollWait(s.queue.waitFD, events, 1000)
	if e != nil || n != 1 {
		t.Fatalf("native completion did not wake: %d %v", n, e)
	}
	if _, e = s.Poll(); e != nil {
		t.Fatal(e)
	}
	r, c := s.pool.Peek(token)
	if c != usb.OK || r.Result.Bytes != 4 || string(r.Buffer[:4]) != "wake" {
		t.Fatal(r, c)
	}
	if c = s.pool.Release(token); c != usb.OK {
		t.Fatal(c)
	}
}

func TestWaitSurvivesRuntimeSignals(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	fds := make([]int, 2)
	if err := syscall.Pipe2(
		fds,
		syscall.O_NONBLOCK|syscall.O_CLOEXEC,
	); err != nil {
		t.Fatal(err)
	}
	epoll, err := syscall.EpollCreate1(syscall.EPOLL_CLOEXEC)
	if err != nil {
		for _, fd := range fds {
			if closeErr := syscall.Close(fd); closeErr != nil {
				t.Error(closeErr)
			}
		}
		t.Fatal(err)
	}
	for _, fd := range append(fds, epoll) {
		t.Cleanup(func() {
			if err := syscall.Close(fd); err != nil {
				t.Error(err)
			}
		})
	}
	if err := syscall.EpollCtl(
		epoll,
		syscall.EPOLL_CTL_ADD,
		fds[0],
		&syscall.EpollEvent{
			Events: syscall.EPOLLIN,
			Fd:     int32(fds[0]),
		},
	); err != nil {
		t.Fatal(err)
	}
	tid := syscall.Gettid()
	done := make(chan error, 1)
	go func() {
		var signalErr error
		for range 20 {
			time.Sleep(time.Millisecond)
			if signalErr = syscall.Tgkill(
				os.Getpid(),
				tid,
				syscall.SIGURG,
			); signalErr != nil {
				break
			}
		}
		_, writeErr := syscall.Write(fds[1], []byte{1})
		done <- errors.Join(signalErr, writeErr)
	}()
	err = (&Session{epoll: epoll}).Wait(time.Second)
	var data [1]byte
	n, readErr := syscall.Read(fds[0], data[:])
	if signalErr := <-done; signalErr != nil {
		t.Fatal(signalErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if readErr != nil || n != 1 || data[0] != 1 {
		t.Fatalf(
			"wait returned before pipe readiness: n=%d data=%v err=%v",
			n,
			data,
			readErr,
		)
	}
}
