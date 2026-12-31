// Control executes a deterministic USB peer against the raw EP0 engine and
// actual class handlers. It is not physical USB enumeration evidence.
package main

import (
	"fmt"
	"testing"

	"github.com/ardnew/softusb/internal/sim"
	"github.com/ardnew/softusb/usb"
)

var harness sim.ControlHarness

func main() {
	checks, c := harness.Run()
	if c != usb.OK {
		panic(fmt.Sprintf("%s: %s", harness.Stage, c.Error()))
	}
	allocations := testing.AllocsPerRun(1000, func() {
		if c := harness.Cycle(); c != usb.OK {
			panic(c.Error())
		}
	})
	fmt.Printf(
		"EP0 and HID/CDC/BOT controls: PASS (%d scenario checks)\n",
		checks,
	)
	fmt.Printf(
		"class control exchange: %.0f allocations/cycle (1000 measured cycles)\n",
		allocations,
	)
	fmt.Printf(
		"wire packets: IN=%d OUT=%d Status=%d terminating-ZLP=%d\n",
		harness.Peer.INPackets,
		harness.Peer.OUTPackets,
		harness.Peer.StatusPackets,
		harness.Peer.ZeroPackets,
	)
	fmt.Printf(
		"native model: address=%d configuration=%d bulk-MPS=%d, physical hardware NOT qualified\n",
		harness.Native.Address,
		harness.Native.Configuration,
		harness.Native.Current[6].Descriptor.MaxPacketSize,
	)
	if allocations != 0 {
		panic("steady-state allocation regression")
	}
}
