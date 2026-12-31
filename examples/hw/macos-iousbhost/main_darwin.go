//go:build darwin && cgo

package main

import (
	"flag"
	"fmt"
	"os"

	darwin "github.com/ardnew/softusb/adapters/darwin"
	"github.com/ardnew/softusb/usb"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	openID := flag.Uint64(
		"open",
		0,
		"open this exact IORegistry registry-entry ID without capture",
	)
	flag.Parse()
	host, err := darwin.NewHost(darwin.Options{
		AttachmentCapacity: 8,
		InterfaceCapacity:  128,
		EndpointCapacity:   512,
	})
	if err != nil {
		return err
	}
	defer host.Close()
	devices, err := host.Devices()
	if err != nil {
		return err
	}
	for _, device := range devices {
		fmt.Printf("registry-id=%d\n", device.ID)
	}
	if *openID == 0 {
		return nil
	}
	session, err := host.Open(darwin.DeviceID(*openID), darwin.SessionOptions{
		NativeBufferLengths: []int{0, 64, 512},
		MaxIsoPackets:       32,
	})
	if err != nil {
		return err
	}
	defer session.Close()
	value, configured := session.ActiveConfiguration()
	fmt.Printf("active-configuration=%d configured=%t attachment=%+v\n",
		value, configured, session.Attachment())
	if configured {
		interfaces, code := session.Interfaces()
		if code != usb.OK {
			return code
		}
		for _, descriptor := range interfaces {
			fmt.Printf(
				"interface=%d alternate=%d endpoints=%d\n",
				descriptor.Number,
				descriptor.Alternate,
				descriptor.NumEndpoints,
			)
		}
	}
	if code := session.Close(); code != usb.OK {
		return code
	}
	if code := host.Close(); code != usb.OK {
		return code
	}
	return nil
}
