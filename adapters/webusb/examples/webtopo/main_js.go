//go:build js && wasm

package main

import (
	"fmt"
	"strconv"
	"strings"
	"syscall/js"

	"github.com/ardnew/softusb/adapters/webusb"
	"github.com/ardnew/softusb/adapters/webusb/internal"
	"github.com/ardnew/softusb/usb"
)

type action struct {
	pair bool
	id   webusb.DeviceID
}

func main() {
	doc := js.Global().Get("document")
	statusEl := doc.Call("getElementById", "status")
	reportEl := doc.Call("getElementById", "report")
	vidInput := doc.Call("getElementById", "vid")
	pairBtn := doc.Call("getElementById", "pair")

	setStatus := func(msg string) {
		statusEl.Set("textContent", msg)
	}

	host, err := webusb.NewHost(webusb.Options{
		AttachmentCapacity: 8,
		InterfaceCapacity:  16,
		EndpointCapacity:   32,
	})
	if err != nil {
		setStatus(fmt.Sprintf("Init error: %v", err))
		js.Global().Get("window").Set("__webtopoReady", true)
		select {}
	}

	devices, err := host.Discover()
	if err != nil {
		setStatus(fmt.Sprintf("Discover failed: %v", err))
	} else {
		setStatus(fmt.Sprintf("Ready — %d previously paired device(s). Click \"Pair & Inspect\" to select a device.", len(devices)))
	}
	js.Global().Get("window").Set("__webtopoReady", true)

	actions := make(chan action, 1)
	onClick := js.FuncOf(func(this js.Value, args []js.Value) any {
		select {
		case actions <- action{pair: true}:
		default:
		}
		return nil
	})
	pairBtn.Call("addEventListener", "click", onClick)

	for act := range actions {
		pairBtn.Set("disabled", true)
		var id webusb.DeviceID
		if act.pair {
			filters, ferr := parseVIDFilter(vidInput.Get("value").String())
			if ferr != nil {
				setStatus(ferr.Error())
				pairBtn.Set("disabled", false)
				continue
			}
			info, err := host.RequestDevice(filters)
			if err != nil {
				setStatus(fmt.Sprintf("Pairing cancelled or failed: %v", err))
				pairBtn.Set("disabled", false)
				continue
			}
			id = info.ID
		} else {
			id = act.id
		}

		rep, err := inspectDevice(host, id)
		if err != nil {
			setStatus(fmt.Sprintf("Inspect failed: %v", err))
		} else {
			setStatus(fmt.Sprintf("Inspected device #%d — %d finding(s)", id, len(rep.Findings)))
			reportEl.Set("innerHTML", FormatHTML(rep))
		}
		pairBtn.Set("disabled", false)
	}
}

func parseVIDFilter(raw string) ([]webusb.DeviceFilter, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	s = strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X")
	v, err := strconv.ParseUint(s, 16, 16)
	if err != nil {
		return nil, fmt.Errorf("invalid hex Vendor ID %q", raw)
	}
	return []webusb.DeviceFilter{{VendorID: uint16(v), HasVendorID: true}}, nil
}

func inspectDevice(host *webusb.Host, id webusb.DeviceID) (Report, error) {
	summary, err := host.Inspect(id)
	if err != nil {
		return Report{}, err
	}
	meta := DeviceMeta{
		Manufacturer: summary.Manufacturer,
		Product:      summary.Product,
		Serial:       summary.Serial,
	}

	session, err := host.Open(id, webusb.SessionOptions{MaxTransfers: 1})
	if err != nil {
		return Report{}, err
	}
	defer session.Close()

	// Read raw device descriptor.
	devBuf := make([]byte, 18)
	n, code, err := session.Control(internal.DeviceDescriptorSetup(), devBuf)
	if err != nil || code != usb.OK {
		return Report{}, fmt.Errorf("read device descriptor: %v (%v)", err, code)
	}
	devBytes := devBuf[:n]
	devDesc, code := usb.DecodeDeviceDescriptor(devBytes)
	if code != usb.OK {
		return Analyze(devBytes, nil, nil, nil, nil, meta), nil
	}

	// Read all advertised configuration descriptors.
	var configs [][]byte
	for idx := range devDesc.NumConfigurations {
		hdr := make([]byte, 9)
		n, code, err := session.Control(internal.ConfigHeaderSetup(idx), hdr)
		if err != nil || code != usb.OK {
			break
		}
		total, code := internal.ParseConfigTotalLength(hdr[:n])
		if code != usb.OK {
			break
		}
		full := make([]byte, total)
		n, code, err = session.Control(internal.ConfigFullSetup(idx, total), full)
		if err != nil || code != usb.OK {
			break
		}
		configs = append(configs, full[:n])
	}

	// Read BOS descriptor + optional WebUSB landing page & MS OS 2.0 set.
	var bosBytes, urlBytes, msosBytes []byte
	if devDesc.USB >= 0x0201 {
		bosHdr := make([]byte, 5)
		setup := usb.Setup{
			RequestType: 0x80,
			Request:     6,
			Value:       uint16(usb.DescriptorBOS) << 8,
			Length:      5,
		}
		if n, code, err := session.Control(setup, bosHdr); err == nil && code == usb.OK {
			if hdr, code := usb.DecodeBOSDescriptor(bosHdr[:n]); code == usb.OK {
				fullBOS := make([]byte, hdr.TotalLength)
				setup.Length = hdr.TotalLength
				if n, code, err := session.Control(setup, fullBOS); err == nil && code == usb.OK {
					bosBytes = fullBOS[:n]
					urlBytes, msosBytes = fetchBOSVendorDescriptors(session, bosBytes)
				}
			}
		}
	}

	return Analyze(devBytes, configs, bosBytes, urlBytes, msosBytes, meta), nil
}

func fetchBOSVendorDescriptors(session *webusb.Session, bosBytes []byte) (urlBytes, msosBytes []byte) {
	if usb.ValidateBOS(bosBytes) != usb.OK {
		return nil, nil
	}
	it := usb.NewDescriptorIter(bosBytes[5:])
	for {
		d, ok, code := it.Next()
		if code != usb.OK || !ok {
			break
		}
		if capWeb, code := usb.DecodeWebUSBPlatformCapability(d.Raw); code == usb.OK && capWeb.LandingPage != 0 {
			buf := make([]byte, 255)
			setup := usb.Setup{
				RequestType: 0xC0,
				Request:     capWeb.VendorCode,
				Value:       uint16(capWeb.LandingPage),
				Index:       usb.WebUSBRequestGetURL,
				Length:      uint16(len(buf)),
			}
			if n, code, err := session.Control(setup, buf); err == nil && code == usb.OK {
				urlBytes = buf[:n]
			}
		}
		if capMS, code := usb.DecodeMSOS20PlatformCapability(d.Raw); code == usb.OK {
			buf := make([]byte, capMS.DescriptorSetLength)
			setup := usb.Setup{
				RequestType: 0xC0,
				Request:     capMS.VendorCode,
				Value:       0,
				Index:       usb.MSOS20RequestGetDescriptorSet,
				Length:      capMS.DescriptorSetLength,
			}
			if n, code, err := session.Control(setup, buf); err == nil && code == usb.OK {
				msosBytes = buf[:n]
			}
		}
	}
	return urlBytes, msosBytes
}
