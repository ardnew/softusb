//go:build linux && (amd64 || arm64)

package linux

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ardnew/softusb/adapters/linux/functionfs"
	"github.com/ardnew/softusb/usb"
)

const dummyTimeout = 3 * time.Second

func TestDummyHCDLoopback(t *testing.T) {
	if os.Getenv("SOFTUSB_TEST_DUMMY_HCD") != "1" {
		t.Skip(
			"set SOFTUSB_TEST_DUMMY_HCD=1 on a provisioned Linux test machine",
		)
	}
	if os.Geteuid() != 0 {
		t.Fatal(
			"dummy_hcd loopback requires root for configfs and usbfs access",
		)
	}
	g := startDummyGadget(t)
	f := g.function
	waitDummyEvent(t, f, functionfs.Enable)
	d := discoverDummyDevice(t, g.serial)
	if d.Speed != usb.Full || d.VendorID != dummyVendor ||
		d.ProductID != dummyProduct {
		t.Fatalf("unexpected loopback device: %+v", d)
	}
	h, err := NewHost(1)
	if err != nil {
		t.Fatal(err)
	}
	s, err := h.Open(d, Limits{Requests: 1, TransferBytes: 512})
	if err != nil {
		t.Fatal(err)
	}
	g.host = s
	cfg := s.Configuration()
	if cfg.Value() != 1 {
		t.Fatalf("unexpected USB configuration %d", cfg.Value())
	}
	claim, err := s.ClaimInterface(0)
	if err != nil {
		t.Fatal(err)
	}
	var eps [2]functionfs.Endpoint
	if n, c := f.Endpoints(eps[:]); n != len(eps) || c != usb.OK {
		t.Fatalf("FunctionFS endpoint mappings: count=%d status=%v", n, c)
	}
	var fOut, fIn, hOut, hIn usb.EndpointID
	for _, ep := range eps {
		addr := ep.Descriptor.Address
		if ep.NativeInterface != 0 {
			t.Fatalf(
				"endpoint %#02x maps to interface %d",
				addr,
				ep.NativeInterface,
			)
		}
		id, err := s.Bind(claim, addr)
		if err != nil {
			t.Fatalf("bind enumerated endpoint %#02x: %v", addr, err)
		}
		if addr.Direction() == usb.In {
			fIn, hIn = ep.ID, id
		} else {
			fOut, hOut = ep.ID, id
		}
	}
	if !hOut.Valid() || !hIn.Valid() {
		t.Fatal("expected one bulk endpoint in each direction")
	}
	t.Logf(
		"enumerated %s at Full Speed: OUT %#02x, IN %#02x",
		d.Node(),
		hOut.Address,
		hIn.Address,
	)

	submitHost := func(ep usb.EndpointID, buf []byte) usb.Token {
		token, c := s.Runtime.Submit(ep, buf, 0)
		if c != usb.OK {
			t.Fatalf(
				"submit usbfs endpoint %#02x: %v (%v)",
				ep.Address,
				c,
				s.LastNativeError(),
			)
		}
		return token
	}
	submitFunction := func(ep usb.EndpointID, buf []byte) usb.Token {
		token, c := f.Submit(ep, buf)
		if c != usb.OK {
			t.Fatalf(
				"submit FunctionFS endpoint %#02x: %v (%v)",
				ep.Address,
				c,
				f.LastNativeError(),
			)
		}
		return token
	}
	hostWait := func(timeout time.Duration) error {
		_, err := s.Wait(timeout)
		return err
	}
	functionWait := func(timeout time.Duration) error {
		if err := f.Wait(timeout); err != nil {
			return err
		}
		_, err := f.Poll()
		return err
	}

	var sent, echoed, received [512]byte
	for _, size := range []int{1, 31, 63, 65, 512} {
		for i := range sent[:size] {
			sent[i] = byte(97*i + size)
		}
		dOut := submitFunction(fOut, echoed[:])
		sOut := submitHost(hOut, sent[:size])
		checkDummyTransfer(t, s.Pool(), sOut, hostWait, size, nil)
		checkDummyTransfer(t, f.Pool(), dOut, functionWait, size, sent[:size])

		dIn := submitFunction(fIn, echoed[:size])
		sIn := submitHost(hIn, received[:size])
		checkDummyTransfer(t, s.Pool(), sIn, hostWait, size, sent[:size])
		checkDummyTransfer(t, f.Pool(), dIn, functionWait, size, nil)
		t.Logf("bulk echo matched all %d bytes", size)
	}

	pending := submitHost(hIn, received[:])
	if n, err := s.Wait(50 * time.Millisecond); n != 0 || err != nil {
		t.Fatalf(
			"idle bulk IN did not stay pending: completions=%d err=%v",
			n,
			err,
		)
	}
	if _, c := s.Pool().Peek(pending); c != usb.InvalidState {
		t.Fatalf("idle bulk IN result was published before removal: %v", c)
	}
	if err := g.deployment.Unbind(); err != nil {
		t.Fatal(err)
	}
	if err := hostWait(dummyTimeout); err != nil && err != usb.Disconnected {
		t.Fatalf("wait for removal result: %v", err)
	}
	removed, c := s.Pool().Peek(pending)
	if c != usb.OK {
		t.Fatalf("unbind did not retire the pending IN: %v", c)
	}
	r := removed.Result
	// The dummy HCD can complete an URB with EPROTO after its endpoint
	// disappears, before usbfs reports that the whole device is gone.
	switch r.Cause {
	case -int64(syscall.EPROTO):
		if r.Status != usb.IOFailure {
			t.Fatalf("lost protocol failure: %+v", r)
		}
	case -int64(syscall.ENODEV), -int64(syscall.ESHUTDOWN):
		if r.Status != usb.Disconnected {
			t.Fatalf("lost shutdown result: %+v", r)
		}
	default:
		t.Fatalf("unexpected native removal result: %+v", r)
	}
	if r.Bytes != 0 || removed.StopRequested {
		t.Fatalf("idle IN reported data or a caller cancellation: %+v", removed)
	}
	if err := hostWait(dummyTimeout); err != usb.Disconnected {
		t.Fatalf("usbfs did not report session disconnection: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	retained, c := s.Pool().Peek(pending)
	got := retained.Result
	if c != usb.OK || got.Status != r.Status || got.Cause != r.Cause ||
		got.Bytes != r.Bytes || retained.StopRequested {
		t.Fatalf("close lost pending IN result: %+v (%v)", retained, c)
	}
	if c = s.Pool().Release(pending); c != usb.OK {
		t.Fatal(c)
	}
	waitDummyEvent(t, f, functionfs.Unbind)
	t.Logf(
		"unbind retired pending IN with %v (%d); result survived close",
		r.Status,
		r.Cause,
	)
}

func discoverDummyDevice(t *testing.T, serial string) DeviceInfo {
	t.Helper()
	deadline := time.Now().Add(dummyTimeout)
	for time.Now().Before(deadline) {
		devices, err := Discover()
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range devices {
			path, err := filepath.EvalSymlinks(d.SystemPath)
			if err != nil ||
				!strings.HasPrefix(path, "/sys/devices/platform/dummy_hcd.0/") {
				continue
			}
			got, err := os.ReadFile(filepath.Join(path, "serial"))
			if err == nil && strings.TrimSpace(string(got)) == serial {
				if _, err := os.Stat(d.Node()); err == nil {
					return d
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("dummy gadget %q did not enumerate on dummy_hcd.0", serial)
	return DeviceInfo{}
}

func waitDummyEvent(
	t *testing.T,
	f *functionfs.Session,
	want functionfs.EventKind,
) {
	t.Helper()
	deadline := time.Now().Add(dummyTimeout)
	for left := time.Until(deadline); left > 0; left = time.Until(deadline) {
		event, err := f.NextEvent()
		switch err {
		case nil:
			if event.Kind == want {
				return
			}
		case syscall.EAGAIN:
			if err := f.Wait(left); err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatal(err)
		}
	}
	t.Fatalf("timed out waiting for FunctionFS event %v", want)
}

func waitDummyResult(
	t *testing.T,
	pool *usb.Pool,
	token usb.Token,
	wait func(time.Duration) error,
) usb.Completion {
	t.Helper()
	deadline := time.Now().Add(dummyTimeout)
	for {
		result, c := pool.Peek(token)
		if c == usb.OK {
			return result
		}
		if c != usb.InvalidState {
			t.Fatal(c)
		}
		left := time.Until(deadline)
		if left <= 0 {
			t.Fatal("timed out waiting for USB transfer result")
		}
		if err := wait(left); err != nil {
			t.Fatal(err)
		}
	}
}

func checkDummyTransfer(
	t *testing.T,
	pool *usb.Pool,
	token usb.Token,
	wait func(time.Duration) error,
	size int,
	want []byte,
) {
	t.Helper()
	result := waitDummyResult(t, pool, token, wait)
	r := result.Result
	if r.Status != usb.OK || r.Cause != 0 || r.Bytes != size {
		t.Fatalf("expected %d transferred bytes, got %+v", size, r)
	}
	if want != nil && !bytes.Equal(result.Buffer[:size], want) {
		t.Fatalf(
			"wrong %d-byte bulk payload: got %x, want %x",
			size,
			result.Buffer[:size],
			want,
		)
	}
	if c := pool.Release(token); c != usb.OK {
		t.Fatal(c)
	}
}
