package simulator

import (
	"encoding/binary"
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestCacheCompletionISOInPreservesScheduledOffsets(t *testing.T) {
	buffer := make([]byte, 8)
	c := &Client{
		pending:         true,
		pendingSequence: 1,
		pendingEndpoint: usb.EndpointID{Address: usb.EndpointAddress(0x81)},
		pendingBuffer:   buffer,
		pendingPackets:  2,
		packets:         make([]usb.PacketResult, 2),
	}
	payload := make([]byte, resultPrefix+2*packetWireSize+6)
	payload[0] = byte(usb.OK)
	binary.LittleEndian.PutUint32(payload[1:5], 6)
	binary.LittleEndian.PutUint16(payload[14:16], 2)
	binary.LittleEndian.PutUint32(payload[resultPrefix:resultPrefix+4], 2)
	payload[resultPrefix+4] = byte(usb.OK)
	second := resultPrefix + packetWireSize
	binary.LittleEndian.PutUint32(payload[second:second+4], 4)
	payload[second+4] = byte(usb.OK)
	copy(payload[resultPrefix+2*packetWireSize:], []byte("abWXYZ"))

	if err := c.cacheCompletion(Frame{
		Type:     MessageComplete,
		Sequence: 1,
		Payload:  payload,
	}); err != nil {
		t.Fatal(err)
	}
	if got, want := string(buffer), "ab\x00\x00WXYZ"; got != want {
		t.Fatalf("ISO IN buffer = %q, want %q", got, want)
	}
}
