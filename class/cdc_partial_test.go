package class

import (
	"bytes"
	"io"
	"testing"

	"github.com/ardnew/softusb/usb"
)

type finiteSerialInput struct{ reader *bytes.Reader }

func (s *finiteSerialInput) ReadData(dst []byte) (int, usb.Code) {
	n, err := io.ReadFull(s.reader, dst)
	if err != nil {
		return n, usb.IOFailure
	}
	return n, usb.OK
}
func (*finiteSerialInput) WriteData([]byte) usb.Code { return usb.Unsupported }
func TestSerialReadPreservesConsumedBytesOnError(t *testing.T) {
	source := finiteSerialInput{reader: bytes.NewReader([]byte("end"))}
	data := CDCData{Consumer: &source}
	var dst [8]byte
	n, code := data.ReadIN(dst[:])
	if code != usb.IOFailure || n != 3 || string(dst[:n]) != "end" {
		t.Fatalf("consumed input lost: n=%d status=%v data=%q", n, code, dst[:])
	}
	n, code = data.ReadIN(dst[:])
	if code != usb.IOFailure || n != 0 {
		t.Fatal("source was replayed", n, code)
	}
}
