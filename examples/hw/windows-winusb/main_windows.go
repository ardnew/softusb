//go:build windows && (amd64 || arm64)

package main

import (
	"fmt"
	"os"

	"github.com/ardnew/softusb/adapters/windows"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) < 2 || len(os.Args) > 3 {
		return fmt.Errorf(
			"usage: open-device <device-interface-class-guid> [exact-device-interface-path]",
		)
	}
	class, err := windows.ParseGUID(os.Args[1])
	if err != nil {
		return err
	}
	devices, err := windows.Discover(class)
	if err != nil {
		return err
	}
	selected := -1
	for i, info := range devices {
		fmt.Printf(
			"USB %04x:%04x address=%d configuration=%d path=%s\n",
			info.VendorID,
			info.ProductID,
			info.Address,
			info.Configuration,
			info.Path,
		)
		if len(os.Args) == 3 && info.Path == os.Args[2] {
			selected = i
		}
	}
	if len(os.Args) == 2 {
		return nil
	}
	if selected < 0 {
		return fmt.Errorf(
			"exact device-interface path was not found under that GUID",
		)
	}
	h, err := windows.NewHost(1)
	if err != nil {
		return err
	}
	session, err := h.Open(
		devices[selected],
		windows.Limits{Requests: 1, TransferBytes: 4096},
	)
	if err != nil {
		return err
	}
	if err := session.Close(); err != nil {
		return err
	}
	fmt.Println("selected session opened and closed without interface claims")
	return nil
}
