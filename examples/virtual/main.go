// Virtual is an executable portable-core qualification, not a physical driver.
package main

import (
	"fmt"
	"testing"
	"unsafe"

	"github.com/ardnew/softusb/host"
	"github.com/ardnew/softusb/internal/sim"
	"github.com/ardnew/softusb/usb"
)

func main() {
	var h sim.Harness
	checks, c := h.Run()
	if c != usb.OK {
		panic(fmt.Sprintf("%s: %s", h.Stage, c.Error()))
	}
	allocations := testing.AllocsPerRun(1000, func() {
		if c := h.Cycle(); c != usb.OK {
			panic(c.Error())
		}
	})
	fmt.Printf("portable core: PASS (%d scenario checks)\n", checks)
	fmt.Printf(
		"submit/retire/handback: %.0f allocations/cycle (1000 measured cycles)\n",
		allocations,
	)
	fmt.Printf(
		"layout bytes: RequestSlot=%d CompletionRecord=%d PacketResult=%d AttachmentRecord=%d InterfaceRecord=%d EndpointRecord=%d\n",
		unsafe.Sizeof(usb.RequestSlot{}),
		unsafe.Sizeof(usb.CompletionRecord{}),
		unsafe.Sizeof(usb.PacketResult{}),
		unsafe.Sizeof(host.AttachmentRecord{}),
		unsafe.Sizeof(host.InterfaceRecord{}),
		unsafe.Sizeof(host.EndpointRecord{}),
	)
	if allocations != 0 {
		panic("steady-state allocation regression")
	}
}
