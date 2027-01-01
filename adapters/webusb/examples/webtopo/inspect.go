package main

import (
	"fmt"
	"html"
	"strings"

	"github.com/ardnew/softusb/usb"
)

// Finding records one descriptor compliance or WebUSB compatibility finding.
type Finding struct {
	Severity string // "error", "warn", "info"
	Scope    string
	Message  string
}

// DeviceMeta holds browser-exposed metadata alongside raw wire descriptors.
type DeviceMeta struct {
	Manufacturer string
	Product      string
	Serial       string
}

// EndpointReport describes one decoded USB endpoint.
type EndpointReport struct {
	Address       usb.EndpointAddress
	TransferType  string
	Direction     string
	MaxPacketSize uint16
	Interval      uint8
}

// InterfaceReport describes one decoded interface alternate setting.
type InterfaceReport struct {
	Number    uint8
	Alternate uint8
	Class     uint8
	Subclass  uint8
	Protocol  uint8
	Endpoints []EndpointReport
}

// ConfigReport describes one decoded configuration descriptor.
type ConfigReport struct {
	Value      uint8
	Attributes uint8
	MaxPowerMA uint16
	Interfaces []InterfaceReport
}

// BOSReport describes a decoded BOS descriptor and recognized capabilities.
type BOSReport struct {
	Present         bool
	TotalLength     uint16
	NumDeviceCaps   uint8
	WebUSB          *usb.WebUSBPlatformCapability
	LandingPageURL  string
	MSOS20          *usb.MSOS20PlatformCapability
	MSOS20SetValid  bool
	MSOS20SetLength int
}

// Report is the complete inspection and lint result for one USB device.
type Report struct {
	Meta     DeviceMeta
	Device   *usb.DeviceDescriptor
	Configs  []ConfigReport
	BOS      BOSReport
	Findings []Finding
}

// Analyze decodes and validates raw USB device, configuration, BOS, WebUSB URL,
// and MS OS 2.0 descriptor blobs.
func Analyze(
	devBytes []byte,
	configBlobs [][]byte,
	bosBytes []byte,
	landingURL []byte,
	msosSet []byte,
	meta DeviceMeta,
) Report {
	r := Report{Meta: meta}

	if len(devBytes) == 0 {
		r.Findings = append(r.Findings, Finding{"error", "device", "missing device descriptor"})
		return r
	}
	dev, code := usb.DecodeDeviceDescriptor(devBytes)
	if code != usb.OK {
		r.Findings = append(r.Findings, Finding{"error", "device", fmt.Sprintf("invalid device descriptor: %v", code)})
		return r
	}
	r.Device = &dev
	if code := usb.ValidateDeviceDescriptor(dev, usb.Full); code != usb.OK {
		r.Findings = append(r.Findings, Finding{"error", "device", fmt.Sprintf("device validation failed: %v", code)})
	}
	if len(configBlobs) != int(dev.NumConfigurations) {
		r.Findings = append(r.Findings, Finding{
			"warn",
			"device",
			fmt.Sprintf("observed %d configuration(s), bNumConfigurations=%d", len(configBlobs), dev.NumConfigurations),
		})
	}

	for i, raw := range configBlobs {
		scope := fmt.Sprintf("config[%d]", i)
		view, code := usb.ParseConfig(raw, usb.Full)
		if code != usb.OK {
			if hv, hc := usb.ParseConfig(raw, usb.High); hc == usb.OK {
				view, code = hv, hc
			}
		}
		if code != usb.OK {
			r.Findings = append(r.Findings, Finding{"error", scope, fmt.Sprintf("configuration parse failed: %v", code)})
			continue
		}
		cd := view.Descriptor()
		cr := ConfigReport{
			Value:      cd.Value,
			Attributes: cd.Attributes,
			MaxPowerMA: uint16(cd.MaxPower) * 2,
		}
		it := usb.NewDescriptorIter(raw[int(raw[0]):])
		var cur *InterfaceReport
		for {
			d, ok, errCode := it.Next()
			if errCode != usb.OK {
				r.Findings = append(r.Findings, Finding{"error", scope, fmt.Sprintf("descriptor walk error: %v", errCode)})
				break
			}
			if !ok {
				break
			}
			switch d.Type {
			case usb.DescriptorInterface:
				iface, errCode := usb.DecodeInterfaceDescriptor(d.Raw)
				if errCode != usb.OK {
					r.Findings = append(r.Findings, Finding{"error", scope, fmt.Sprintf("invalid interface descriptor: %v", errCode)})
					continue
				}
				cr.Interfaces = append(cr.Interfaces, InterfaceReport{
					Number:    iface.Number,
					Alternate: iface.Alternate,
					Class:     iface.Class,
					Subclass:  iface.Subclass,
					Protocol:  iface.Protocol,
				})
				cur = &cr.Interfaces[len(cr.Interfaces)-1]
				if isWebUSBProtectedClass(iface.Class) {
					r.Findings = append(r.Findings, Finding{
						"warn",
						fmt.Sprintf("if%d.alt%d", iface.Number, iface.Alternate),
						fmt.Sprintf("class 0x%02x (%s) is protected by browsers and blocked from WebUSB claimInterface", iface.Class, className(iface.Class)),
					})
				}
			case usb.DescriptorEndpoint:
				ep, errCode := usb.DecodeEndpointDescriptor(d.Raw)
				if errCode != usb.OK {
					r.Findings = append(r.Findings, Finding{"error", scope, fmt.Sprintf("invalid endpoint descriptor: %v", errCode)})
					continue
				}
				if cur != nil {
					dir := "OUT"
					if ep.Address&0x80 != 0 {
						dir = "IN"
					}
					cur.Endpoints = append(cur.Endpoints, EndpointReport{
						Address:       ep.Address,
						TransferType:  transferTypeName(ep.TransferType()),
						Direction:     dir,
						MaxPacketSize: ep.MaxPacketSize,
						Interval:      ep.Interval,
					})
				}
			}
		}
		r.Configs = append(r.Configs, cr)
	}

	analyzeBOS(&r, dev, bosBytes, landingURL, msosSet)
	return r
}

func analyzeBOS(r *Report, dev usb.DeviceDescriptor, bosBytes, landingURL, msosSet []byte) {
	if len(bosBytes) == 0 {
		if dev.USB >= 0x0201 {
			r.Findings = append(r.Findings, Finding{"info", "bos", "bcdUSB >= 2.01 but no BOS descriptor was returned"})
		}
		return
	}
	r.BOS.Present = true
	if dev.USB < 0x0201 {
		r.Findings = append(r.Findings, Finding{"error", "bos", fmt.Sprintf("BOS present but bcdUSB=0x%04x (< 0x0201)", dev.USB)})
	}
	if code := usb.ValidateBOS(bosBytes); code != usb.OK {
		r.Findings = append(r.Findings, Finding{"error", "bos", fmt.Sprintf("BOS validation failed: %v", code)})
		return
	}
	hdr, _ := usb.DecodeBOSDescriptor(bosBytes)
	r.BOS.TotalLength = hdr.TotalLength
	r.BOS.NumDeviceCaps = hdr.NumDeviceCaps

	it := usb.NewDescriptorIter(bosBytes[5:])
	for {
		d, ok, code := it.Next()
		if code != usb.OK || !ok {
			break
		}
		if capWeb, code := usb.DecodeWebUSBPlatformCapability(d.Raw); code == usb.OK {
			c := capWeb
			r.BOS.WebUSB = &c
			if len(landingURL) != 0 {
				scheme, body, errCode := usb.DecodeWebUSBURL(landingURL)
				if errCode != usb.OK {
					r.Findings = append(r.Findings, Finding{"error", "webusb", fmt.Sprintf("invalid landing page URL descriptor: %v", errCode)})
				} else {
					r.BOS.LandingPageURL = formatWebUSBURL(scheme, body)
				}
			}
			continue
		}
		if capMS, code := usb.DecodeMSOS20PlatformCapability(d.Raw); code == usb.OK {
			c := capMS
			r.BOS.MSOS20 = &c
			if len(msosSet) != 0 {
				r.BOS.MSOS20SetLength = len(msosSet)
				if errCode := usb.ValidateMSOS20DescriptorSet(msosSet); errCode != usb.OK {
					r.Findings = append(r.Findings, Finding{"error", "msos20", fmt.Sprintf("MS OS 2.0 descriptor set invalid: %v", errCode)})
				} else {
					r.BOS.MSOS20SetValid = true
				}
			}
		}
	}
}

// FormatText renders r as an lsusb-style plain-text tree and lint summary.
func FormatText(r Report) string {
	var b strings.Builder
	if r.Device == nil {
		b.WriteString("Device: <unavailable>\n")
	} else {
		d := r.Device
		fmt.Fprintf(&b, "Device %04x:%04x  USB %x.%02x  Class=0x%02x (%s)  EP0 MPS=%d\n",
			d.VendorID, d.ProductID, d.USB>>8, d.USB&0xff, d.Class, className(d.Class), d.MaxPacketSize0)
		if r.Meta.Manufacturer != "" || r.Meta.Product != "" || r.Meta.Serial != "" {
			fmt.Fprintf(&b, "  Strings: mfr=%q prod=%q serial=%q\n",
				r.Meta.Manufacturer, r.Meta.Product, r.Meta.Serial)
		}
	}
	for _, cfg := range r.Configs {
		fmt.Fprintf(&b, "  Config %d  Attr=0x%02x  MaxPower=%dmA\n", cfg.Value, cfg.Attributes, cfg.MaxPowerMA)
		for _, iface := range cfg.Interfaces {
			fmt.Fprintf(&b, "    Interface %d (alt %d)  Class=0x%02x/%02x/%02x (%s)\n",
				iface.Number, iface.Alternate, iface.Class, iface.Subclass, iface.Protocol, className(iface.Class))
			for _, ep := range iface.Endpoints {
				fmt.Fprintf(&b, "      EP 0x%02x  %-11s %-3s  MPS=%d  Interval=%d\n",
					uint8(ep.Address), ep.TransferType, ep.Direction, ep.MaxPacketSize, ep.Interval)
			}
		}
	}
	if r.BOS.Present {
		fmt.Fprintf(&b, "  BOS  TotalLength=%d  NumDeviceCaps=%d\n", r.BOS.TotalLength, r.BOS.NumDeviceCaps)
		if r.BOS.WebUSB != nil {
			fmt.Fprintf(&b, "    WebUSB  Version=0x%04x  VendorCode=0x%02x  LandingPage=%d",
				r.BOS.WebUSB.Version, r.BOS.WebUSB.VendorCode, r.BOS.WebUSB.LandingPage)
			if r.BOS.LandingPageURL != "" {
				fmt.Fprintf(&b, "  URL=%s", r.BOS.LandingPageURL)
			}
			b.WriteByte('\n')
		}
		if r.BOS.MSOS20 != nil {
			fmt.Fprintf(&b, "    MS OS 2.0  WinVer=0x%08x  SetLen=%d  VendorCode=0x%02x",
				r.BOS.MSOS20.WindowsVersion, r.BOS.MSOS20.DescriptorSetLength, r.BOS.MSOS20.VendorCode)
			if r.BOS.MSOS20SetLength > 0 {
				fmt.Fprintf(&b, "  SetValid=%v (%d B)", r.BOS.MSOS20SetValid, r.BOS.MSOS20SetLength)
			}
			b.WriteByte('\n')
		}
	}
	if len(r.Findings) == 0 {
		b.WriteString("Lint: 0 findings (OK)\n")
	} else {
		fmt.Fprintf(&b, "Lint: %d finding(s)\n", len(r.Findings))
		for _, f := range r.Findings {
			fmt.Fprintf(&b, "  [%s] %s: %s\n", strings.ToUpper(f.Severity), f.Scope, f.Message)
		}
	}
	return b.String()
}

// FormatHTML renders r as escaped HTML cards for the browser UI.
func FormatHTML(r Report) string {
	var b strings.Builder
	b.WriteString(`<section class="card"><h2>Device</h2>`)
	if r.Device == nil {
		b.WriteString(`<p>Unavailable</p>`)
	} else {
		d := r.Device
		fmt.Fprintf(&b, `<p><strong>%04x:%04x</strong> &middot; USB %x.%02x &middot; Class <code>0x%02x</code> (%s) &middot; EP0 MPS %d</p>`,
			d.VendorID, d.ProductID, d.USB>>8, d.USB&0xff, d.Class, html.EscapeString(className(d.Class)), d.MaxPacketSize0)
		if r.Meta.Manufacturer != "" || r.Meta.Product != "" || r.Meta.Serial != "" {
			fmt.Fprintf(&b, `<p class="muted">%s &mdash; %s (SN: %s)</p>`,
				html.EscapeString(r.Meta.Manufacturer),
				html.EscapeString(r.Meta.Product),
				html.EscapeString(r.Meta.Serial))
		}
	}
	b.WriteString(`</section>`)

	if r.BOS.Present {
		b.WriteString(`<section class="card"><h2>BOS &amp; Platform Capabilities</h2><ul>`)
		fmt.Fprintf(&b, `<li>BOS header: %d bytes, %d capability(ies)</li>`, r.BOS.TotalLength, r.BOS.NumDeviceCaps)
		if r.BOS.WebUSB != nil {
			fmt.Fprintf(&b, `<li><strong>WebUSB</strong> v%x.%02x &middot; VendorCode <code>0x%02x</code>`,
				r.BOS.WebUSB.Version>>8, r.BOS.WebUSB.Version&0xff, r.BOS.WebUSB.VendorCode)
			if r.BOS.LandingPageURL != "" {
				fmt.Fprintf(&b, ` &middot; Landing page: <code>%s</code>`, html.EscapeString(r.BOS.LandingPageURL))
			}
			b.WriteString(`</li>`)
		}
		if r.BOS.MSOS20 != nil {
			fmt.Fprintf(&b, `<li><strong>MS OS 2.0</strong> WinVer <code>0x%08x</code> &middot; Set %d B &middot; VendorCode <code>0x%02x</code>`,
				r.BOS.MSOS20.WindowsVersion, r.BOS.MSOS20.DescriptorSetLength, r.BOS.MSOS20.VendorCode)
			if r.BOS.MSOS20SetLength > 0 {
				fmt.Fprintf(&b, ` &middot; Set valid: <strong>%v</strong>`, r.BOS.MSOS20SetValid)
			}
			b.WriteString(`</li>`)
		}
		b.WriteString(`</ul></section>`)
	}

	b.WriteString(`<section class="card"><h2>Lint Findings</h2>`)
	if len(r.Findings) == 0 {
		b.WriteString(`<p class="badge ok">0 findings — all checks passed</p>`)
	} else {
		b.WriteString(`<ul>`)
		for _, f := range r.Findings {
			fmt.Fprintf(&b, `<li><span class="badge %s">%s</span> <code>%s</code>: %s</li>`,
				html.EscapeString(f.Severity),
				html.EscapeString(strings.ToUpper(f.Severity)),
				html.EscapeString(f.Scope),
				html.EscapeString(f.Message))
		}
		b.WriteString(`</ul>`)
	}
	b.WriteString(`</section>`)

	fmt.Fprintf(&b, `<section class="card"><h2>Topology Tree</h2><pre>%s</pre></section>`,
		html.EscapeString(FormatText(r)))
	return b.String()
}

func formatWebUSBURL(scheme uint8, body string) string {
	switch scheme {
	case usb.WebUSBSchemeHTTP:
		return "http://" + body
	case usb.WebUSBSchemeHTTPS:
		return "https://" + body
	default:
		return body
	}
}

func isWebUSBProtectedClass(c uint8) bool {
	switch c {
	case 0x01, 0x03, 0x08, 0x0b, 0x0e, 0x10, 0xe0:
		return true
	default:
		return false
	}
}

func className(c uint8) string {
	switch c {
	case 0x00:
		return "Per-Interface"
	case 0x01:
		return "Audio"
	case 0x02:
		return "CDC"
	case 0x03:
		return "HID"
	case 0x08:
		return "Mass Storage"
	case 0x09:
		return "Hub"
	case 0x0a:
		return "CDC-Data"
	case 0x0b:
		return "Smart Card"
	case 0x0e:
		return "Video"
	case 0x10:
		return "Audio/Video"
	case 0xe0:
		return "Wireless"
	case 0xef:
		return "Misc"
	case 0xff:
		return "Vendor Specific"
	default:
		return "Other"
	}
}

func transferTypeName(t usb.TransferType) string {
	switch t {
	case usb.Control:
		return "Control"
	case usb.Isochronous:
		return "Isochronous"
	case usb.Bulk:
		return "Bulk"
	case usb.Interrupt:
		return "Interrupt"
	default:
		return "Unknown"
	}
}
