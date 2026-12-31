package main

import (
	"fmt"

	"github.com/ardnew/softusb/class"
	"github.com/ardnew/softusb/device"
	"github.com/ardnew/softusb/usb"
)

type terminal struct {
	buffer        [256]byte
	head          int
	tail          int
	count         int
	coding        class.CDCLineCoding
	dtr           bool
	rts           bool
	breakDuration uint16
}

func (t *terminal) ReadData(dst []byte) (int, usb.Code) {
	n := min(len(dst), t.count)
	for i := range n {
		dst[i] = t.buffer[t.head]
		t.head = (t.head + 1) % len(t.buffer)
	}
	t.count -= n
	return n, usb.OK
}

func (t *terminal) WriteData(src []byte) usb.Code {
	if len(src) > len(t.buffer)-t.count {
		return usb.ShortBuffer
	}
	for _, b := range src {
		t.buffer[t.tail] = b
		t.tail = (t.tail + 1) % len(t.buffer)
	}
	t.count += len(src)
	return usb.OK
}

func (t *terminal) SetLineCoding(v class.CDCLineCoding) usb.Code {
	t.coding = v
	return usb.OK
}

func (t *terminal) SetControlLineState(dtr, rts bool) usb.Code {
	t.dtr, t.rts = dtr, rts
	return usb.OK
}

func (t *terminal) SendBreak(duration uint16) usb.Code {
	t.breakDuration = duration
	return usb.OK
}

func must(code usb.Code) {
	if code != usb.OK {
		panic(code)
	}
}

func main() {
	app := &terminal{}
	acm := class.CDCACM{
		ControlInterface:    0,
		LineCoding:          class.CDCLineCoding{Rate: 9600, DataBits: 8},
		SetLineCoding:       app,
		SetControlLineState: app,
		SendBreak:           app,
	}
	var scratch [16]byte
	setCoding := usb.Setup{
		RequestType: 0x21,
		Request:     0x20,
		Index:       0,
		Length:      7,
	}
	reply, code := acm.Control(setCoding, scratch[:])
	if code != usb.OK || reply.Kind != device.DataOUT {
		panic("SET_LINE_CODING setup rejected")
	}
	must(acm.ControlOUT(setCoding, []byte{0x00, 0xc2, 0x01, 0, 0, 0, 8}))
	_, code = acm.Control(
		usb.Setup{RequestType: 0x21, Request: 0x22, Index: 0, Value: 3},
		scratch[:],
	)
	must(code)

	data := class.CDCData{Interface: 1, Consumer: app}
	must(data.WriteOUT([]byte("serial input\n")))
	var outgoing [32]byte
	n, code := data.ReadIN(outgoing[:])
	must(code)
	fmt.Printf("bulk echo: %s", outgoing[:n])
	fmt.Printf("line coding: %d baud, %d data bits; DTR=%v RTS=%v\n",
		acm.LineCoding.Rate, acm.LineCoding.DataBits, app.dtr, app.rts)

	must(
		acm.SetSerialState(
			class.CDCSerialStateReceiveCarrier | class.CDCSerialStateTransmitCarrier,
		),
	)
	var notification [10]byte
	n, ready, code := acm.NextNotification(notification[:])
	must(code)
	if !ready {
		panic("serial-state notification unavailable")
	}
	fmt.Printf("interrupt notification: % x\n", notification[:n])
}
