package class

import "github.com/ardnew/softusb/usb"

const (
	CDCSerialStateReceiveCarrier uint16 = 1 << iota
	CDCSerialStateTransmitCarrier
	CDCSerialStateBreak
	CDCSerialStateRing
	CDCSerialStateFraming
	CDCSerialStateParity
	CDCSerialStateOverrun
)

const (
	cdcPersistentState = CDCSerialStateReceiveCarrier | CDCSerialStateTransmitCarrier
	cdcTransientState  = CDCSerialStateBreak | CDCSerialStateRing | CDCSerialStateFraming | CDCSerialStateParity | CDCSerialStateOverrun
)

// SetSerialState queues a CDC SERIAL_STATE notification when the UART state
// changes. Only the seven defined PSTN state bits are accepted.
func (c *CDCACM) SetSerialState(state uint16) usb.Code {
	if c == nil {
		return usb.InvalidState
	}
	if state&^(cdcPersistentState|cdcTransientState) != 0 {
		return usb.Malformed
	}
	if c.serialState != state {
		c.serialState = state
		c.notificationPending = true
	}
	return usb.OK
}

// SerialState returns the current host-visible UART state bits.
func (c *CDCACM) SerialState() uint16 {
	if c == nil {
		return 0
	}
	return c.serialState
}

// NextNotification encodes one 10-byte CDC SERIAL_STATE notification for the
// interrupt IN endpoint. Event bits are consumed after a successful encode;
// carrier bits remain until another state transition.
func (c *CDCACM) NextNotification(
	dst []byte,
) (n int, ready bool, code usb.Code) {
	if c == nil {
		return 0, false, usb.InvalidState
	}
	if !c.notificationPending {
		return 0, false, usb.OK
	}
	if len(dst) < 10 {
		return 0, false, usb.ShortBuffer
	}
	dst[0] = 0xa1
	dst[1] = 0x20
	dst[2] = 0
	dst[3] = 0
	dst[4] = c.ControlInterface
	dst[5] = 0
	dst[6] = 2
	dst[7] = 0
	dst[8] = byte(c.serialState)
	dst[9] = byte(c.serialState >> 8)
	c.serialState &= cdcPersistentState
	c.notificationPending = false
	return 10, true, usb.OK
}

// CDCDataConsumer separates bulk data storage from ACM control state. WriteData
// must accept the full packet or return a failure code; ReadData returns the
// number of bytes produced in dst.
type CDCDataConsumer interface {
	ReadData(dst []byte) (int, usb.Code)
	WriteData(src []byte) usb.Code
}

// CDCData is the packet boundary adapter for one CDC Data interface.
type CDCData struct {
	Interface uint8
	Consumer  CDCDataConsumer
}

func (d *CDCData) InterfaceNumber() uint8 { return d.Interface }

// WriteOUT delivers one complete bulk OUT packet to the serial consumer.
func (d *CDCData) WriteOUT(packet []byte) usb.Code {
	if d == nil || d.Consumer == nil {
		return usb.InvalidState
	}
	return d.Consumer.WriteData(packet)
}

// ReadIN fills bulk IN data. A nonzero count remains valid on consumer error;
// those bytes may already have been consumed and must not be silently lost.
func (d *CDCData) ReadIN(dst []byte) (int, usb.Code) {
	if d == nil || d.Consumer == nil {
		return 0, usb.InvalidState
	}
	n, code := d.Consumer.ReadData(dst)
	if n < 0 || n > len(dst) {
		return 0, usb.Malformed
	}
	return n, code
}
