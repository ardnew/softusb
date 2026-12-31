//go:build linux && (amd64 || arm64)

// plan validates caller-selected gadget values without changing system state.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/ardnew/softusb/adapters/linux/gadget"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	var c gadget.Config
	flag.StringVar(
		&c.ConfigFSRoot,
		"configfs-root",
		"/sys/kernel/config/usb_gadget",
		"existing configfs mount root",
	)
	flag.StringVar(
		&c.UDCClassRoot,
		"udc-root",
		"/sys/class/udc",
		"UDC class root",
	)
	flag.StringVar(
		&c.MountRoot,
		"mount-root",
		"/run/softusb",
		"caller-selected mount root",
	)
	flag.StringVar(&c.Name, "name", "", "new gadget name")
	flag.StringVar(
		&c.FunctionFSName,
		"functionfs",
		"",
		"new FunctionFS instance name",
	)
	flag.StringVar(
		&c.MountPoint,
		"mount-point",
		"",
		"FunctionFS mount point under -mount-root",
	)
	vendor := flag.Uint("vendor", 0, "USB vendor ID")
	product := flag.Uint("product", 0, "USB product ID")
	power := flag.Uint(
		"power-ma",
		100,
		"parent USB configuration maximum current in milliamps",
	)
	flag.BoolVar(
		&c.HighSpeed,
		"high-speed",
		false,
		"parent supports Full and High Speed function images",
	)
	flag.Parse()
	if *vendor > 65535 || *product > 65535 {
		return fmt.Errorf("vendor/product IDs exceed 16 bits")
	}
	c.VendorID, c.ProductID = uint16(*vendor), uint16(*product)
	if *power > 500 {
		return fmt.Errorf("USB 2 current exceeds 500 mA")
	}
	c.MaxPowerMA, c.Attributes = uint16(*power), 0x80
	c.BCDUSB, c.BCDDevice, c.ConfigurationValue = 0x0200, 0x0100, 1
	c.Manufacturer, c.Product, c.Serial, c.Configuration = "SoftUSB", "SoftUSB Gadget", "softusb", "FunctionFS"
	if _, err := gadget.New(c); err != nil {
		return err
	}
	fmt.Printf(
		"valid plan (no changes): gadget=%s FunctionFS=%s mount=%s vendor=%04x product=%04x\n",
		c.Name,
		c.FunctionFSName,
		c.MountPoint,
		c.VendorID,
		c.ProductID,
	)
	return nil
}
