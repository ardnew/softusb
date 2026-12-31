//go:build linux && (amd64 || arm64)

// inspect lists cached identities or reads descriptors from one selected node.
// Optional cancellation checks require an explicit interface and IN endpoint.
// It never resets devices, detaches drivers, or changes configuration or power.
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	linux "github.com/ardnew/softusb/adapters/linux"
	"github.com/ardnew/softusb/usb"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() (err error) {
	bus := flag.Uint("bus", 0, "exact USB bus; omit to list cached metadata")
	address := flag.Uint(
		"address",
		0,
		"exact kernel USB device number (usbfs node suffix), not a wire address",
	)
	number := flag.Int(
		"interface",
		-1,
		"explicit interface for cancellation check",
	)
	cancelIN := flag.Uint(
		"cancel-in",
		0,
		"explicit idle bulk/interrupt IN endpoint for cancellation check",
	)
	flag.Parse()
	if (*number >= 0) != (*cancelIN != 0) || *number > 63 || *cancelIN > 255 {
		return fmt.Errorf(
			"select both -interface and a valid -cancel-in endpoint",
		)
	}
	if *cancelIN != 0 &&
		(!usb.EndpointAddress(*cancelIN).Valid() || usb.EndpointAddress(*cancelIN).Direction() != usb.In || usb.EndpointAddress(*cancelIN).Number() == 0) {
		return fmt.Errorf("cancellation requires a nonzero IN endpoint")
	}
	devices, err := linux.Discover()
	if err != nil {
		return err
	}
	if *bus == 0 && *address == 0 {
		if *number >= 0 {
			return fmt.Errorf(
				"select the exact bus and address before claiming",
			)
		}
		for _, d := range devices {
			fmt.Printf(
				"%03d:%03d %04x:%04x speed=%d\n",
				d.Bus,
				d.Address,
				d.VendorID,
				d.ProductID,
				d.Speed,
			)
		}
		return nil
	}
	if *bus == 0 || *address == 0 {
		return fmt.Errorf("select both -bus and -address")
	}
	for _, d := range devices {
		if uint(d.Bus) != *bus || uint(d.Address) != *address {
			continue
		}
		h, err := linux.NewHost(1)
		if err != nil {
			return err
		}
		limits := linux.Limits{Requests: 4, TransferBytes: 65535, IsoPackets: 8}
		session, err := h.Open(d, limits)
		if err != nil {
			return err
		}
		defer func() {
			if closeErr := session.Close(); err == nil {
				err = closeErr
			}
		}()
		token, c := session.SubmitControl(
			usb.Setup{RequestType: 0x80, Request: 6, Value: 0x0100, Length: 18},
			make([]byte, 18),
		)
		if c != usb.OK {
			return fmt.Errorf(
				"submit: %v (errno %v)",
				c,
				session.LastNativeError(),
			)
		}
		completion, err := await(session, token)
		if err != nil {
			return err
		}
		if completion.Result.Status != usb.OK {
			return fmt.Errorf(
				"native result: %v cause=%d",
				completion.Result.Status,
				completion.Result.Cause,
			)
		}
		descriptor, c := usb.DecodeDeviceDescriptor(
			completion.Buffer[:completion.Result.Bytes],
		)
		if c != usb.OK {
			return c
		}
		if descriptor.VendorID != d.VendorID ||
			descriptor.ProductID != d.ProductID {
			return fmt.Errorf(
				"native descriptor identity differs from discovery",
			)
		}
		fmt.Printf(
			"native descriptor: %03d:%03d %04x:%04x USB=%04x EP0=%d configuration=%d bytes=%d\n",
			d.Bus,
			d.Address,
			descriptor.VendorID,
			descriptor.ProductID,
			descriptor.USB,
			descriptor.MaxPacketSize0,
			session.Configuration().Value(),
			completion.Result.Bytes,
		)
		if c = session.Pool().Release(token); c != usb.OK {
			return c
		}
		if *number < 0 {
			return nil
		}
		claim, err := session.ClaimInterface(uint8(*number))
		if err != nil {
			return err
		}
		ep, err := session.Bind(claim, usb.EndpointAddress(*cancelIN))
		if err != nil {
			return err
		}
		first, c := session.Runtime.Submit(ep, make([]byte, 512), 0)
		if c != usb.OK {
			return c
		}
		second, c := session.Runtime.Submit(ep, make([]byte, 512), 0)
		if c != usb.OK {
			return c
		}
		if c = session.CancelRequest(first); c != usb.OK {
			return c
		}
		if _, c = session.Pool().Peek(first); c != usb.InvalidState {
			return fmt.Errorf("discard published before reap: %v", c)
		}
		completion, err = await(session, first)
		if err != nil {
			return err
		}
		fmt.Printf(
			"discard/reap: status=%v cause=%d bytes=%d stop=%v\n",
			completion.Result.Status,
			completion.Result.Cause,
			completion.Result.Bytes,
			completion.StopRequested,
		)
		sibling, siblingCode := session.Pool().Peek(second)
		if siblingCode == usb.OK && sibling.Result.Status == usb.Cancelled &&
			!sibling.StopRequested {
			return fmt.Errorf("request cancellation stopped its sibling")
		}
		if err = session.Close(); err != nil {
			return err
		}
		for _, token := range []usb.Token{first, second} {
			completion, c := session.Pool().Peek(token)
			if c != usb.OK {
				return fmt.Errorf("close lost result: %v", c)
			}
			fmt.Printf(
				"retained after close: status=%v cause=%d bytes=%d stop=%v\n",
				completion.Result.Status,
				completion.Result.Cause,
				completion.Result.Bytes,
				completion.StopRequested,
			)
			if c = session.Pool().Release(token); c != usb.OK {
				return c
			}
		}
		reopened, err := h.Open(d, limits)
		if err != nil {
			return err
		}
		defer func() {
			if closeErr := reopened.Close(); err == nil {
				err = closeErr
			}
		}()
		if reopened.Attachment() == session.Attachment() {
			return fmt.Errorf("reopen reused an attachment generation")
		}
		if _, c = reopened.Runtime.Submit(
			ep,
			make([]byte, 1),
			0,
		); c != usb.Stale {
			return fmt.Errorf("reopen accepted a stale endpoint: %v", c)
		}
		fmt.Println(
			"reopen: fresh generation; stale endpoint rejected; prior interface released",
		)
		return nil
	}
	return fmt.Errorf("selected node was not discovered")
}

func await(session *linux.Session, token usb.Token) (usb.Completion, error) {
	end := time.Now().Add(3 * time.Second)
	for {
		completion, c := session.Pool().Peek(token)
		if c == usb.OK {
			return completion, nil
		}
		if c != usb.InvalidState {
			return usb.Completion{}, c
		}
		left := time.Until(end)
		if left <= 0 {
			return usb.Completion{}, fmt.Errorf(
				"native result deadline exceeded",
			)
		}
		if n, err := session.Wait(left); err != nil {
			if n > 0 {
				if completion, c := session.Pool().Peek(token); c == usb.OK {
					return completion, nil
				}
			}
			return usb.Completion{}, err
		}
	}
}
