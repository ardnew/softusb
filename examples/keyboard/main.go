package main

import (
	"fmt"
	"time"

	"github.com/ardnew/softusb/class"
	"github.com/ardnew/softusb/usb"
)

var keyboardDescriptor = []byte{
	0x05, 0x01, 0x09, 0x06, 0xa1, 0x01, 0x05, 0x07,
	0x19, 0xe0, 0x29, 0xe7, 0x15, 0x00, 0x25, 0x01,
	0x75, 0x01, 0x95, 0x08, 0x81, 0x02, 0x95, 0x01,
	0x75, 0x08, 0x81, 0x01, 0x95, 0x05, 0x75, 0x01,
	0x05, 0x08, 0x19, 0x01, 0x29, 0x05, 0x91, 0x02,
	0x95, 0x01, 0x75, 0x03, 0x91, 0x01, 0x95, 0x06,
	0x75, 0x08, 0x15, 0x00, 0x25, 0x65, 0x05, 0x07,
	0x19, 0x00, 0x29, 0x65, 0x81, 0x00, 0xc0,
}

type keyboard struct {
	input [8]byte
	leds  byte
}

func (k *keyboard) ReadReport(
	reportType, id uint8,
	dst []byte,
) (int, usb.Code) {
	if reportType != class.HIDInputReport || id != 0 ||
		len(dst) != len(k.input) {
		return 0, usb.Malformed
	}
	copy(dst, k.input[:])
	return len(k.input), usb.OK
}

func (k *keyboard) WriteReport(reportType, id uint8, payload []byte) usb.Code {
	if reportType != class.HIDOutputReport || id != 0 || len(payload) != 1 {
		return usb.Malformed
	}
	k.leds = payload[0] & 0x1f
	return usb.OK
}

func main() {
	app := &keyboard{}
	hid := class.HID{
		ReportDescriptor: keyboardDescriptor,
		Reports: []class.HIDReport{
			{Type: class.HIDInputReport, Buffer: make([]byte, 8)},
			{Type: class.HIDOutputReport, Buffer: make([]byte, 1)},
		},
		Boot:      true,
		GetReport: app,
		SetReport: app,
	}
	var packet [8]byte
	n, ready, code := hid.ReadInterruptIn(time.Unix(0, 0), packet[:])
	if code != usb.OK || !ready {
		panic("initial keyboard report unavailable")
	}
	fmt.Printf("keyboard report: % x\n", packet[:n])

	app.input[2] = 0x04 // application key state: the 'a' usage
	n, ready, code = hid.ReadInterruptIn(time.Unix(0, 1), packet[:])
	if code != usb.OK || !ready {
		panic("changed keyboard report unavailable")
	}
	fmt.Printf("key press report: % x\n", packet[:n])

	if code = hid.WriteInterruptOut([]byte{0x02}); code != usb.OK {
		panic("keyboard LED report rejected")
	}
	fmt.Printf("application LED state: %02x\n", app.leds)
}
