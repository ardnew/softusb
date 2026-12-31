//go:build windows && (amd64 || arm64)

package windows

import (
	"testing"
	"unsafe"

	"github.com/ardnew/softusb/usb"
)

func TestSubmissionAndIsochronousDirectionPolicy(t *testing.T) {
	if !submissionAccepted(true, 0) {
		t.Fatal("synchronous native completion was rejected")
	}
	if !submissionAccepted(false, errorIOPending) {
		t.Fatal("ERROR_IO_PENDING was rejected")
	}
	if submissionAccepted(false, errorInvalidData) {
		t.Fatal("failed native submission was accepted")
	}
	if !isochDirectionSupported(usb.EndpointAddress(0x81)) {
		t.Fatal("isochronous IN was rejected")
	}
	if isochDirectionSupported(usb.EndpointAddress(0x01)) {
		t.Fatal(
			"isochronous OUT was accepted without exact packet byte results",
		)
	}
}

func TestCompletionRetainsPartialErrorAfterDetachAndClose(t *testing.T) {
	h, err := NewHost(1)
	if err != nil {
		t.Fatal(err)
	}
	attachment, code := h.state.Attach(1, 9, usb.High)
	if code != usb.OK {
		t.Fatalf("Attach: %v", code)
	}
	endpoint := usb.EndpointID{
		Attachment: attachment,
		Epoch:      1,
		Address:    usb.EndpointAddress(0x81),
	}
	buffer := make([]byte, 4)
	s := Session{
		host:       h,
		attachment: attachment,
		limits:     Limits{Requests: 1, TransferBytes: len(buffer)},
	}
	if code := s.pool.Init(
		make([]usb.RequestSlot, 1),
		make([]usb.CompletionRecord, 1),
		nil,
		1,
		uint32(len(buffer)),
	); code != usb.OK {
		t.Fatalf("Pool.Init: %v", code)
	}
	token, code := s.pool.Begin(endpoint, buffer, 0, 1)
	if code != usb.OK {
		t.Fatalf("Pool.Begin: %v", code)
	}
	if code := s.pool.ResolveSubmit(token, true); code != usb.OK {
		t.Fatalf("ResolveSubmit: %v", code)
	}
	s.pool.StopAccepting()
	if code := h.state.Detach(attachment); code != usb.OK {
		t.Fatalf("Detach: %v", code)
	}
	s.detached = true
	if _, _, _, code := h.state.Snapshot(attachment); code != usb.Stale {
		t.Fatalf("detached attachment snapshot = %v, want stale", code)
	}
	reconnected, code := h.state.Attach(1, 9, usb.High)
	if code != usb.OK {
		t.Fatalf("reconnect Attach: %v", code)
	}
	if reconnected == attachment {
		t.Fatal("reconnect reused stale attachment generation")
	}

	nativePayload, nativeCode := virtualAlloc(uintptr(len(buffer)))
	s.payload = nativePayload
	if s.payload == nil {
		t.Fatalf("VirtualAlloc: %d", nativeCode)
	}
	defer func() {
		if s.payload != nil {
			if code := virtualFree(s.payload); code != 0 {
				t.Errorf("VirtualFree: %d", code)
			}
		}
	}()
	copy(
		unsafe.Slice((*byte)(s.payload), len(buffer)),
		[]byte{0xde, 0xad, 0xbe, 0xef},
	)
	s.requests = []nativeRequest{
		{
			active:          true,
			token:           token,
			buffer:          buffer,
			direction:       usb.In,
			transferType:    usb.Bulk,
			interfaceHandle: 1,
		},
	}
	s.operations = []nativeOperation{
		{request: 0, interfaceHandle: 1, active: true},
	}
	s.pending = 1
	if code := s.completeOperation(
		&s.operations[0],
		false,
		3,
		errorOperationAborted,
	); code != usb.OK {
		t.Fatalf("completeOperation: %v", code)
	}
	if s.pending != 0 {
		t.Fatalf("pending = %d after completion", s.pending)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close with unconsumed result: %v", err)
	}
	completion, code := s.pool.Take(token, nil)
	if code != usb.OK {
		t.Fatalf("Take after Close: %v", code)
	}
	if completion.Result.Status != usb.Cancelled ||
		completion.Result.Bytes != 3 ||
		completion.Result.Cause != int64(errorOperationAborted) {
		t.Fatalf("completion result = %+v", completion.Result)
	}
	if buffer[0] != 0xde || buffer[1] != 0xad || buffer[2] != 0xbe ||
		buffer[3] != 0 {
		t.Fatalf("partial payload = %x", buffer)
	}
}
