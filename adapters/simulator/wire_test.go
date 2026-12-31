package simulator

import (
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

type timeoutReadError struct{}

func (timeoutReadError) Error() string   { return "timed out" }
func (timeoutReadError) Timeout() bool   { return true }
func (timeoutReadError) Temporary() bool { return true }

type stagedReader struct {
	data     []byte
	offset   int
	timedOut bool
}

func (r *stagedReader) Read(dst []byte) (int, error) {
	if r.offset == len(r.data) {
		return 0, io.EOF
	}
	end := len(r.data)
	if !r.timedOut && end > 10 {
		end = 10
	}
	n := copy(dst, r.data[r.offset:end])
	r.offset += n
	if !r.timedOut {
		r.timedOut = true
		return n, timeoutReadError{}
	}
	return n, nil
}

func TestDecoderKeepsPartialFrameAcrossTimeout(t *testing.T) {
	var wire testWriter
	if err := WriteFrame(
		&wire,
		MessageControl,
		9,
		[]byte("control"),
	); err != nil {
		t.Fatal(err)
	}
	reader := &stagedReader{data: wire.data}
	decoder := NewDecoder(32)
	if _, err := decoder.Next(reader); !errors.Is(err, ErrNeedMore) {
		t.Fatalf("first Next error = %v, want ErrNeedMore", err)
	}
	frame, err := decoder.Next(reader)
	if err != nil {
		t.Fatal(err)
	}
	if frame.Type != MessageControl || frame.Sequence != 9 ||
		string(frame.Payload) != "control" {
		t.Fatalf("decoded frame = %+v", frame)
	}
}

func TestDecoderRejectsTruncatedAndOversizedBodies(t *testing.T) {
	var wire testWriter
	if err := WriteFrame(
		&wire,
		MessageTransfer,
		1,
		[]byte("1234"),
	); err != nil {
		t.Fatal(err)
	}
	decoder := NewDecoder(4)
	if _, err := decoder.Next(
		bytesReader(wire.data[:len(wire.data)-1]),
	); !errors.Is(
		err,
		ErrTruncatedFrame,
	) {
		t.Fatalf("truncated frame error = %v", err)
	}
	var header [HeaderSize]byte
	copy(header[:4], wireMagic)
	binary.LittleEndian.PutUint16(header[4:6], WireVersion)
	header[6] = byte(MessageTransfer)
	binary.LittleEndian.PutUint64(header[8:16], 1)
	binary.LittleEndian.PutUint32(header[16:20], 5)
	decoder = NewDecoder(4)
	if _, err := decoder.Next(
		bytesReader(header[:]),
	); !errors.Is(
		err,
		ErrFrameTooLarge,
	) {
		t.Fatalf("oversized frame error = %v", err)
	}
}

type finalErrReader struct {
	data []byte
	err  error
}

func (r *finalErrReader) Read(dst []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, r.err
	}
	n := copy(dst, r.data)
	r.data = r.data[n:]
	if len(r.data) == 0 {
		return n, r.err
	}
	return n, nil
}

func TestDecoderFinishesFrameWhenFinalBytesArriveWithError(t *testing.T) {
	var wire testWriter
	if err := WriteFrame(&wire, MessageTransfer, 42, []byte("done")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "timeout", err: timeoutReadError{}},
		{name: "eof", err: io.EOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decoder := NewDecoder(32)
			frame, err := decoder.Next(&finalErrReader{
				data: append([]byte(nil), wire.data...),
				err:  tc.err,
			})
			if err != nil {
				t.Fatalf("Next error = %v, want nil", err)
			}
			if frame.Type != MessageTransfer || frame.Sequence != 42 ||
				string(frame.Payload) != "done" {
				t.Fatalf("decoded frame = %+v", frame)
			}
		})
	}
}

type testWriter struct{ data []byte }

func (w *testWriter) Write(
	p []byte,
) (int, error) {
	w.data = append(w.data, p...)
	return len(p), nil
}

type testReader struct{ data []byte }

func bytesReader(data []byte) *testReader { return &testReader{data: data} }
func (r *testReader) Read(dst []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := copy(dst, r.data)
	r.data = r.data[n:]
	return n, nil
}
