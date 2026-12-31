package class

import (
	"testing"

	"github.com/ardnew/softusb/usb"
)

func TestCDCDescriptorCapabilitiesMatchConsumerAndInterface(t *testing.T) {
	consumer := &testCDCConsumer{}
	acm := &CDCACM{ControlInterface: 4, SetLineCoding: consumer}
	d := CDCDescriptors{
		BCDCDC:           0x0110,
		ControlInterface: 4,
		DataInterface:    9,
		ACMCapabilities:  2,
		ACM:              acm,
	}
	if d.Validate() != usb.Unsupported {
		t.Fatal(
			"advertised line-coding capability without control-line consumer",
		)
	}
	acm.SetControlLineState = consumer
	if d.Validate() != usb.OK {
		t.Fatal(
			"rejected advertised line-coding capability with both consumers",
		)
	}
	acm.SetControlLineState = nil
	acm.ControlInterface = 5
	if d.Validate() != usb.Malformed {
		t.Fatal("accepted descriptor/handler control-interface mismatch")
	}
}
