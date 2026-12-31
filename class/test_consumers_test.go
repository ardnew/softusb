package class

import "github.com/ardnew/softusb/usb"

type testReportConsumer struct{ calls *int }

func (c *testReportConsumer) ReadReport(
	_, _ uint8,
	dst []byte,
) (int, usb.Code) {
	if len(dst) == 0 {
		return 0, usb.ShortBuffer
	}
	clear(dst)
	dst[0] = 9
	return len(dst), usb.OK
}

func (c *testReportConsumer) WriteReport(_, _ uint8, payload []byte) usb.Code {
	*c.calls = *c.calls + 1
	if payload[0] != 5 {
		return usb.Malformed
	}
	return usb.OK
}

type testCDCConsumer struct {
	failRate uint32
	dtr, rts *bool
}

func (c *testCDCConsumer) SetLineCoding(v CDCLineCoding) usb.Code {
	if c.failRate != 0 && v.Rate == c.failRate {
		return usb.IOFailure
	}
	return usb.OK
}

func (c *testCDCConsumer) SetControlLineState(dtr, rts bool) usb.Code {
	if c.dtr != nil {
		*c.dtr = dtr
	}
	if c.rts != nil {
		*c.rts = rts
	}
	return usb.OK
}
func (c *testCDCConsumer) SendBreak(uint16) usb.Code { return usb.OK }

type testBOTTransport struct {
	calls  *int
	halted bool
	toggle uint8
}

func (c *testBOTTransport) ResetTransport() usb.Code { *c.calls = *c.calls + 1; return usb.OK }

func (c *testBOTTransport) BusReset() usb.Code {
	*c.calls = *c.calls + 1
	c.halted, c.toggle = false, 0
	return usb.OK
}
