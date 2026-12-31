package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"strings"

	"github.com/ardnew/softusb/usb"
)

// LintFinding records one usb-lint compliance warning or error.
type LintFinding struct {
	Severity string `json:"severity"`
	Scope    string `json:"scope"`
	Message  string `json:"message"`
}

// SplitDescriptorBlob splits a concatenated device + configuration descriptor
// blob (such as Linux sysfs /sys/bus/usb/devices/<dev>/descriptors).
func SplitDescriptorBlob(blob []byte) (*usb.DeviceDescriptor, [][]byte, []LintFinding) {
	if len(blob) == 0 {
		return nil, nil, nil
	}
	dev, code := usb.DecodeDeviceDescriptor(blob)
	if code != usb.OK {
		return nil, nil, []LintFinding{{
			Severity: "error",
			Scope:    "device",
			Message:  fmt.Sprintf("decode device descriptor: %v", code),
		}}
	}
	offset := int(blob[0])
	var configs [][]byte
	var findings []LintFinding
	for offset < len(blob) {
		cfg, code := usb.DecodeConfigDescriptor(blob[offset:])
		if code != usb.OK {
			findings = append(findings, LintFinding{
				Severity: "error",
				Scope:    fmt.Sprintf("config[%d]", len(configs)),
				Message:  fmt.Sprintf("decode config header at offset %d: %v", offset, code),
			})
			break
		}
		total := int(cfg.TotalLength)
		if total < 9 || offset+total > len(blob) {
			findings = append(findings, LintFinding{
				Severity: "error",
				Scope:    fmt.Sprintf("config[%d]", len(configs)),
				Message:  fmt.Sprintf("truncated configuration: wTotalLength=%d, remaining=%d", total, len(blob)-offset),
			})
			configs = append(configs, blob[offset:])
			break
		}
		configs = append(configs, blob[offset:offset+total])
		offset += total
	}
	return &dev, configs, findings
}

func isSuperSpeed(n *Node) bool {
	if strings.HasPrefix(n.SpeedLabel, "5000") ||
		strings.HasPrefix(n.SpeedLabel, "10000") ||
		strings.HasPrefix(n.SpeedLabel, "20000") {
		return true
	}
	return n.Speed == 0 && n.Device != nil && n.Device.USB >= 0x0300
}

// LintNode validates n's device and configuration descriptors using softusb's
// usb package rules plus SuperSpeed and basic class-specific checks.
func LintNode(n *Node) []LintFinding {
	findings := append([]LintFinding(nil), n.Lint...)
	if n.Device == nil {
		return findings
	}
	ss := isSuperSpeed(n)
	if ss {
		if n.Device.NumConfigurations == 0 {
			findings = append(findings, LintFinding{
				Severity: "error",
				Scope:    "device",
				Message:  "bNumConfigurations must be >= 1",
			})
		}
		if n.Device.MaxPacketSize0 != 9 {
			findings = append(findings, LintFinding{
				Severity: "error",
				Scope:    "device",
				Message:  fmt.Sprintf("SuperSpeed bMaxPacketSize0=%d, want 9 (512 bytes)", n.Device.MaxPacketSize0),
			})
		}
	} else if n.Speed != 0 {
		if code := usb.ValidateDeviceDescriptor(*n.Device, n.Speed); code != usb.OK {
			findings = append(findings, LintFinding{
				Severity: "error",
				Scope:    "device",
				Message:  fmt.Sprintf("ValidateDeviceDescriptor(%s): %v", formatSpeed(n.Speed, ""), code),
			})
		}
	}

	if len(n.RawConfigs) > 0 && len(n.RawConfigs) != int(n.Device.NumConfigurations) {
		findings = append(findings, LintFinding{
			Severity: "warn",
			Scope:    "device",
			Message:  fmt.Sprintf("observed %d configuration descriptor(s), bNumConfigurations=%d", len(n.RawConfigs), n.Device.NumConfigurations),
		})
	}

	for i, raw := range n.RawConfigs {
		scope := fmt.Sprintf("config[%d]", i)
		if !ss && n.Speed != 0 {
			if _, code := usb.ParseConfig(raw, n.Speed); code != usb.OK {
				findings = append(findings, LintFinding{
					Severity: "error",
					Scope:    scope,
					Message:  fmt.Sprintf("ParseConfig(%s): %v", formatSpeed(n.Speed, ""), code),
				})
			}
		} else {
			findings = append(findings, lintSuperSpeedConfig(scope, raw)...)
		}
		findings = append(findings, lintConfigClasses(scope, raw)...)
	}
	return findings
}

func lintSuperSpeedConfig(scope string, raw []byte) []LintFinding {
	var findings []LintFinding
	cfg, code := usb.DecodeConfigDescriptor(raw)
	if code != usb.OK {
		return []LintFinding{{Severity: "error", Scope: scope, Message: fmt.Sprintf("DecodeConfigDescriptor: %v", code)}}
	}
	if int(cfg.TotalLength) != len(raw) {
		findings = append(findings, LintFinding{
			Severity: "error",
			Scope:    scope,
			Message:  fmt.Sprintf("wTotalLength=%d does not match buffer length %d", cfg.TotalLength, len(raw)),
		})
	}
	if cfg.Value == 0 {
		findings = append(findings, LintFinding{
			Severity: "error",
			Scope:    scope,
			Message:  "bConfigurationValue must be non-zero",
		})
	}
	it := usb.NewDescriptorIter(raw)
	expectCompanion := false
	var lastEP uint8
	for {
		d, ok, code := it.Next()
		if code != usb.OK {
			findings = append(findings, LintFinding{
				Severity: "error",
				Scope:    scope,
				Message:  fmt.Sprintf("descriptor framing error: %v", code),
			})
			break
		}
		if !ok {
			break
		}
		if expectCompanion {
			if d.Type != 0x30 || len(d.Raw) < 6 {
				findings = append(findings, LintFinding{
					Severity: "error",
					Scope:    fmt.Sprintf("%s/ep0x%02x", scope, lastEP),
					Message:  "missing SuperSpeed Endpoint Companion descriptor (0x30)",
				})
			}
			expectCompanion = false
		}
		if d.Type == usb.DescriptorEndpoint {
			ep, code := usb.DecodeEndpointDescriptor(d.Raw)
			if code != usb.OK {
				findings = append(findings, LintFinding{
					Severity: "error",
					Scope:    scope,
					Message:  fmt.Sprintf("DecodeEndpointDescriptor: %v", code),
				})
			} else {
				expectCompanion = true
				lastEP = uint8(ep.Address)
			}
		}
	}
	if expectCompanion {
		findings = append(findings, LintFinding{
			Severity: "error",
			Scope:    fmt.Sprintf("%s/ep0x%02x", scope, lastEP),
			Message:  "missing SuperSpeed Endpoint Companion descriptor (0x30)",
		})
	}
	return findings
}

func lintConfigClasses(scope string, raw []byte) []LintFinding {
	type ifaceState struct {
		desc       usb.InterfaceDescriptor
		hasHID     bool
		hasCDC     bool
		hasIntIn   bool
		hasBulkIn  bool
		hasBulkOut bool
	}
	var findings []LintFinding
	var cur *ifaceState
	flush := func() {
		if cur == nil {
			return
		}
		ifScope := fmt.Sprintf("%s/if%d.%d", scope, cur.desc.Number, cur.desc.Alternate)
		switch cur.desc.Class {
		case 0x03: // HID
			if !cur.hasHID {
				findings = append(findings, LintFinding{
					Severity: "error",
					Scope:    ifScope,
					Message:  "HID interface missing HID descriptor (0x21)",
				})
			}
			if !cur.hasIntIn {
				findings = append(findings, LintFinding{
					Severity: "warn",
					Scope:    ifScope,
					Message:  "HID interface has no interrupt IN endpoint",
				})
			}
		case 0x08: // Mass Storage
			if cur.desc.Subclass == 0x06 && cur.desc.Protocol == 0x50 {
				if !cur.hasBulkIn || !cur.hasBulkOut {
					findings = append(findings, LintFinding{
						Severity: "error",
						Scope:    ifScope,
						Message:  "Mass Storage BOT interface requires both bulk IN and bulk OUT endpoints",
					})
				}
			}
		case 0x02: // CDC Control
			if cur.desc.Subclass == 0x02 && !cur.hasCDC {
				findings = append(findings, LintFinding{
					Severity: "warn",
					Scope:    ifScope,
					Message:  "CDC ACM interface missing class-specific functional descriptors (0x24)",
				})
			}
		}
	}

	it := usb.NewDescriptorIter(raw)
	for {
		d, ok, code := it.Next()
		if code != usb.OK || !ok {
			break
		}
		switch d.Type {
		case usb.DescriptorInterface:
			flush()
			if ifc, c := usb.DecodeInterfaceDescriptor(d.Raw); c == usb.OK {
				cur = &ifaceState{desc: ifc}
			} else {
				cur = nil
			}
		case 0x21: // HID
			if cur != nil && len(d.Raw) >= 9 {
				cur.hasHID = true
			}
		case 0x24: // CS_INTERFACE (CDC, Audio, Video)
			if cur != nil {
				cur.hasCDC = true
			}
		case usb.DescriptorEndpoint:
			if cur == nil {
				continue
			}
			ep, c := usb.DecodeEndpointDescriptor(d.Raw)
			if c != usb.OK {
				continue
			}
			isIn := ep.Address&0x80 != 0
			switch ep.Attributes & 0x03 {
			case 0x02: // Bulk
				if isIn {
					cur.hasBulkIn = true
				} else {
					cur.hasBulkOut = true
				}
			case 0x03: // Interrupt
				if isIn {
					cur.hasIntIn = true
				}
			}
		}
	}
	flush()
	return findings
}

// RenderVerbose writes the topology tree with full descriptor dumps and
// usb-lint results beneath each node.
func RenderVerbose(w io.Writer, roots []*TreeNode) {
	for _, root := range roots {
		renderTreeHeader(w, root)
		renderNodeDescriptors(w, &root.Node, "  ")
		for _, child := range root.Children {
			renderVerboseBranch(w, child, 1)
		}
	}
}

func renderVerboseBranch(w io.Writer, n *TreeNode, depth int) {
	renderBranchLine(w, n, depth)
	renderNodeDescriptors(w, &n.Node, strings.Repeat("    ", depth)+"    ")
	for _, child := range n.Children {
		renderVerboseBranch(w, child, depth+1)
	}
}

func renderNodeDescriptors(w io.Writer, n *Node, pad string) {
	if n.Device != nil {
		d := n.Device
		ep0 := fmt.Sprintf("%d", d.MaxPacketSize0)
		if d.USB >= 0x0300 && d.MaxPacketSize0 < 16 {
			ep0 = fmt.Sprintf("%d (2^%d=%d)", d.MaxPacketSize0, d.MaxPacketSize0, 1<<d.MaxPacketSize0)
		}
		fmt.Fprintf(w, "%sDevice Descriptor: bcdUSB=%s class=%02x/%02x/%02x ep0=%s id=%04x:%04x bcdDev=%s configs=%d\n",
			pad, formatBCD(d.USB), d.Class, d.Subclass, d.Protocol, ep0,
			d.VendorID, d.ProductID, formatBCD(d.Device), d.NumConfigurations)
	}
	if n.Manufacturer != "" || n.Product != "" || n.Serial != "" {
		var parts []string
		if n.Manufacturer != "" {
			parts = append(parts, fmt.Sprintf("iManufacturer=%q", n.Manufacturer))
		}
		if n.Product != "" {
			parts = append(parts, fmt.Sprintf("iProduct=%q", n.Product))
		}
		if n.Serial != "" {
			parts = append(parts, fmt.Sprintf("iSerial=%q", n.Serial))
		}
		fmt.Fprintf(w, "%sStrings: %s\n", pad, strings.Join(parts, " "))
	}
	for _, raw := range n.RawConfigs {
		dumpConfigDescriptors(w, raw, pad)
	}
	if n.Device != nil || len(n.Lint) > 0 {
		if len(n.Lint) == 0 {
			fmt.Fprintf(w, "%susb-lint: OK\n", pad)
		} else {
			for _, f := range n.Lint {
				fmt.Fprintf(w, "%susb-lint [%s] %s: %s\n", pad, strings.ToUpper(f.Severity), f.Scope, f.Message)
			}
		}
	}
}

func dumpConfigDescriptors(w io.Writer, raw []byte, pad string) {
	it := usb.NewDescriptorIter(raw)
	var currentClass uint8
	for {
		d, ok, code := it.Next()
		if code != usb.OK || !ok {
			break
		}
		switch d.Type {
		case usb.DescriptorConfiguration:
			if cfg, c := usb.DecodeConfigDescriptor(d.Raw); c == usb.OK {
				fmt.Fprintf(w, "%sConfiguration %d: wTotalLength=%d ifaces=%d attr=0x%02x maxPower=%d\n",
					pad, cfg.Value, cfg.TotalLength, cfg.NumInterfaces, cfg.Attributes, cfg.MaxPower)
			}
		case usb.DescriptorInterfaceAssociation:
			if iad, c := usb.DecodeInterfaceAssociationDescriptor(d.Raw); c == usb.OK {
				fmt.Fprintf(w, "%s  IAD: firstIf=%d count=%d class=%02x/%02x/%02x (%s)\n",
					pad, iad.FirstInterface, iad.InterfaceCount, iad.FunctionClass, iad.FunctionSubclass, iad.FunctionProtocol, className(iad.FunctionClass))
			}
		case usb.DescriptorInterface:
			if ifc, c := usb.DecodeInterfaceDescriptor(d.Raw); c == usb.OK {
				currentClass = ifc.Class
				fmt.Fprintf(w, "%s  Interface %d alt %d: eps=%d class=%02x/%02x/%02x (%s)\n",
					pad, ifc.Number, ifc.Alternate, ifc.NumEndpoints, ifc.Class, ifc.Subclass, ifc.Protocol, className(ifc.Class))
			}
		case usb.DescriptorEndpoint:
			if ep, c := usb.DecodeEndpointDescriptor(d.Raw); c == usb.OK {
				dir := "OUT"
				if ep.Address&0x80 != 0 {
					dir = "IN"
				}
				fmt.Fprintf(w, "%s    Endpoint 0x%02x (%s %s): maxPkt=%d interval=%d\n",
					pad, ep.Address, dir, transferTypeName(ep.Attributes&0x03), ep.MaxPacketSize, ep.Interval)
			}
		case 0x30: // SuperSpeed Endpoint Companion
			if len(d.Raw) >= 6 {
				bytesPerInterval := binary.LittleEndian.Uint16(d.Raw[4:6])
				fmt.Fprintf(w, "%s      SS Endpoint Companion: maxBurst=%d attr=0x%02x bytesPerInterval=%d\n",
					pad, d.Raw[2], d.Raw[3], bytesPerInterval)
			}
		case 0x21: // HID (under class 0x03) or class-specific (e.g. CCID under 0x0b)
			if currentClass == 0x03 && len(d.Raw) >= 9 {
				bcdHID := binary.LittleEndian.Uint16(d.Raw[2:4])
				reportLen := binary.LittleEndian.Uint16(d.Raw[7:9])
				fmt.Fprintf(w, "%s    HID Descriptor: bcdHID=%s country=%d descriptors=%d reportLen=%d\n",
					pad, formatBCD(bcdHID), d.Raw[4], d.Raw[5], reportLen)
			} else {
				fmt.Fprintf(w, "%s    Class Descriptor 0x21: len=%d\n", pad, len(d.Raw))
			}
		case 0x24: // Class-specific interface
			if len(d.Raw) >= 3 {
				fmt.Fprintf(w, "%s    CS_INTERFACE: subtype=0x%02x len=%d\n", pad, d.Raw[2], len(d.Raw))
			}
		}
	}
}

func formatBCD(v uint16) string {
	return fmt.Sprintf("%x.%02x", v>>8, v&0xff)
}

func transferTypeName(t uint8) string {
	switch t {
	case 0:
		return "Control"
	case 1:
		return "Isochronous"
	case 2:
		return "Bulk"
	case 3:
		return "Interrupt"
	default:
		return "Unknown"
	}
}
