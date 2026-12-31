package main

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/ardnew/softusb/usb"
)

// InterfaceInfo describes one active USB interface on a device when available
// from the host OS without opening the device.
type InterfaceInfo struct {
	Number uint8  `json:"number"`
	Class  uint8  `json:"class"`
	Driver string `json:"driver,omitempty"`
}

// Node is one OS-independent USB topology observation.
type Node struct {
	Bus          uint16                `json:"bus"`
	BusID        string                `json:"bus_id,omitempty"`
	PortPath     []uint8               `json:"port_path,omitempty"`
	Address      uint8                 `json:"address"`
	VendorID     uint16                `json:"vendor_id"`
	ProductID    uint16                `json:"product_id"`
	Class        uint8                 `json:"class"`
	Speed        usb.Speed             `json:"speed,omitempty"`
	SpeedLabel   string                `json:"speed_label,omitempty"`
	Manufacturer string                `json:"manufacturer,omitempty"`
	Product      string                `json:"product,omitempty"`
	Serial       string                `json:"serial,omitempty"`
	IsHub        bool                  `json:"is_hub,omitempty"`
	IsRootHub    bool                  `json:"is_root_hub,omitempty"`
	Interfaces   []InterfaceInfo       `json:"interfaces,omitempty"`
	Device       *usb.DeviceDescriptor `json:"device_descriptor,omitempty"`
	RawConfigs   [][]byte              `json:"-"`
	Lint         []LintFinding         `json:"lint,omitempty"`
}

// TreeNode links a Node to its downstream hub children.
type TreeNode struct {
	Node
	Children []*TreeNode `json:"children,omitempty"`
}

type nodeKey struct {
	bus  uint16
	path string
}

// BuildTree organizes flat Node observations into one sorted tree per USB bus.
func BuildTree(nodes []Node) []*TreeNode {
	sorted := slices.Clone(nodes)
	slices.SortFunc(sorted, compareNodes)

	byKey := make(map[nodeKey]*TreeNode, len(sorted))
	roots := make([]*TreeNode, 0)

	ensureRoot := func(bus uint16, busID string) *TreeNode {
		k := nodeKey{bus: bus}
		if r, ok := byKey[k]; ok {
			return r
		}
		r := &TreeNode{
			Node: Node{
				Bus:       bus,
				BusID:     busID,
				Class:     0x09,
				IsHub:     true,
				IsRootHub: true,
			},
		}
		byKey[k] = r
		roots = append(roots, r)
		return r
	}

	for _, n := range sorted {
		k := nodeKey{bus: n.Bus, path: portKey(n.PortPath)}
		if existing, ok := byKey[k]; ok {
			// Replace synthesized placeholder with real observation.
			n.PortPath = slices.Clone(n.PortPath)
			existing.Node = n
			continue
		}
		tn := &TreeNode{Node: n}
		tn.PortPath = slices.Clone(n.PortPath)
		byKey[k] = tn

		if len(n.PortPath) == 0 {
			tn.IsRootHub = true
			tn.IsHub = true
			roots = append(roots, tn)
			continue
		}
		parent := findParent(byKey, n.Bus, n.PortPath)
		if parent == nil {
			parent = ensureRoot(n.Bus, n.BusID)
		}
		parent.Children = append(parent.Children, tn)
	}

	slices.SortFunc(roots, func(a, b *TreeNode) int {
		return cmp.Compare(a.Bus, b.Bus)
	})
	for _, r := range roots {
		sortChildren(r)
	}
	return roots
}

func findParent(byKey map[nodeKey]*TreeNode, bus uint16, path []uint8) *TreeNode {
	for n := len(path) - 1; n >= 0; n-- {
		if p, found := byKey[nodeKey{bus: bus, path: portKey(path[:n])}]; found {
			return p
		}
	}
	return nil
}

// DeviceFilter matches USB devices by optional VendorID and/or ProductID.
type DeviceFilter struct {
	HasVendor  bool
	VendorID   uint16
	HasProduct bool
	ProductID  uint16
}

// ParseDeviceFilter parses an lsusb -d filter ("[vid]:[pid]" in hex).
func ParseDeviceFilter(spec string) (DeviceFilter, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return DeviceFilter{}, nil
	}
	vidStr, pidStr, ok := strings.Cut(spec, ":")
	if !ok {
		return DeviceFilter{}, fmt.Errorf("invalid -d filter %q: expected [vid]:[pid]", spec)
	}
	var f DeviceFilter
	if vidStr != "" {
		v, err := parseHex16(vidStr)
		if err != nil {
			return DeviceFilter{}, fmt.Errorf("invalid vendor id %q: %w", vidStr, err)
		}
		f.HasVendor, f.VendorID = true, v
	}
	if pidStr != "" {
		p, err := parseHex16(pidStr)
		if err != nil {
			return DeviceFilter{}, fmt.Errorf("invalid product id %q: %w", pidStr, err)
		}
		f.HasProduct, f.ProductID = true, p
	}
	if !f.HasVendor && !f.HasProduct {
		return DeviceFilter{}, fmt.Errorf("invalid -d filter %q: specify vendor or product id", spec)
	}
	return f, nil
}

func parseHex16(s string) (uint16, error) {
	s = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(s), "0x"), "0X")
	v, err := strconv.ParseUint(s, 16, 16)
	return uint16(v), err
}

func (f DeviceFilter) Active() bool { return f.HasVendor || f.HasProduct }

func (f DeviceFilter) Match(n Node) bool {
	if f.HasVendor && n.VendorID != f.VendorID {
		return false
	}
	if f.HasProduct && n.ProductID != f.ProductID {
		return false
	}
	return true
}

// FilterNodes returns only nodes matching f.
func FilterNodes(nodes []Node, f DeviceFilter) []Node {
	if !f.Active() {
		return nodes
	}
	out := make([]Node, 0, len(nodes))
	for _, n := range nodes {
		if f.Match(n) {
			out = append(out, n)
		}
	}
	return out
}

// FilterTree prunes branches with no matching node while keeping ancestor hubs
// so the full path from root controller to each matching device stays intact.
func FilterTree(roots []*TreeNode, f DeviceFilter) []*TreeNode {
	if !f.Active() {
		return roots
	}
	var kept []*TreeNode
	for _, r := range roots {
		if pruned := filterBranch(r, f); pruned != nil {
			kept = append(kept, pruned)
		}
	}
	return kept
}

func filterBranch(n *TreeNode, f DeviceFilter) *TreeNode {
	var keptChildren []*TreeNode
	for _, c := range n.Children {
		if pruned := filterBranch(c, f); pruned != nil {
			keptChildren = append(keptChildren, pruned)
		}
	}
	if !f.Match(n.Node) && len(keptChildren) == 0 {
		return nil
	}
	cp := *n
	cp.Children = keptChildren
	return &cp
}

func sortChildren(t *TreeNode) {
	slices.SortFunc(t.Children, func(a, b *TreeNode) int {
		return comparePortPaths(a.PortPath, b.PortPath)
	})
	for _, c := range t.Children {
		sortChildren(c)
	}
}

func compareNodes(a, b Node) int {
	if c := cmp.Compare(a.Bus, b.Bus); c != 0 {
		return c
	}
	if c := cmp.Compare(len(a.PortPath), len(b.PortPath)); c != 0 {
		return c
	}
	return comparePortPaths(a.PortPath, b.PortPath)
}

func comparePortPaths(a, b []uint8) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if c := cmp.Compare(a[i], b[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(a), len(b))
}

func portKey(path []uint8) string {
	if len(path) == 0 {
		return ""
	}
	var b strings.Builder
	for i, p := range path {
		if i > 0 {
			b.WriteByte('.')
		}
		b.WriteString(strconv.Itoa(int(p)))
	}
	return b.String()
}

// RenderTree writes an lsusb -t style indented topology tree.
func RenderTree(w io.Writer, roots []*TreeNode) {
	for _, root := range roots {
		renderTreeHeader(w, root)
		for _, child := range root.Children {
			renderBranch(w, child, 1)
		}
	}
}

func renderTreeHeader(w io.Writer, root *TreeNode) {
	fmt.Fprintf(w, "/:  Bus %03d", root.Bus)
	if root.Address != 0 {
		fmt.Fprintf(w, ".Port 1: Dev %d", root.Address)
	}
	fmt.Fprintf(w, ", Class=%s", className(root.Class))
	if s := formatSpeed(root.Speed, root.SpeedLabel); s != "" {
		fmt.Fprintf(w, ", %s", s)
	}
	if root.VendorID != 0 || root.ProductID != 0 {
		fmt.Fprintf(w, ", ID %04x:%04x", root.VendorID, root.ProductID)
	}
	if root.Product != "" {
		fmt.Fprintf(w, " %s", root.Product)
	} else if root.BusID != "" {
		fmt.Fprintf(w, " [%s]", root.BusID)
	}
	fmt.Fprintln(w)
}

func renderBranch(w io.Writer, n *TreeNode, depth int) {
	renderBranchLine(w, n, depth)
	for _, child := range n.Children {
		renderBranch(w, child, depth+1)
	}
}

func renderBranchLine(w io.Writer, n *TreeNode, depth int) {
	indent := strings.Repeat("    ", depth)
	port := uint8(0)
	if len(n.PortPath) > 0 {
		port = n.PortPath[len(n.PortPath)-1]
	}
	fmt.Fprintf(w, "%s|__ Port %03d: Dev %03d", indent, port, n.Address)
	if len(n.Interfaces) == 0 {
		fmt.Fprintf(w, ", Class=%s", className(n.Class))
	} else {
		fmt.Fprintf(w, ", If %d, Class=%s", n.Interfaces[0].Number, className(n.Interfaces[0].Class))
		if n.Interfaces[0].Driver != "" {
			fmt.Fprintf(w, ", Driver=%s", n.Interfaces[0].Driver)
		}
	}
	if s := formatSpeed(n.Speed, n.SpeedLabel); s != "" {
		fmt.Fprintf(w, ", %s", s)
	}
	if n.VendorID != 0 || n.ProductID != 0 {
		fmt.Fprintf(w, ", ID %04x:%04x", n.VendorID, n.ProductID)
	}
	if n.Product != "" {
		fmt.Fprintf(w, " %s", n.Product)
	}
	fmt.Fprintln(w)

	for i := 1; i < len(n.Interfaces); i++ {
		ifc := n.Interfaces[i]
		fmt.Fprintf(w, "%s|__ Port %03d: Dev %03d, If %d, Class=%s", indent, port, n.Address, ifc.Number, className(ifc.Class))
		if ifc.Driver != "" {
			fmt.Fprintf(w, ", Driver=%s", ifc.Driver)
		}
		if s := formatSpeed(n.Speed, n.SpeedLabel); s != "" {
			fmt.Fprintf(w, ", %s", s)
		}
		fmt.Fprintln(w)
	}
}

// RenderList writes a flat lsusb-style device list.
func RenderList(w io.Writer, nodes []Node) {
	sorted := slices.Clone(nodes)
	slices.SortFunc(sorted, compareNodes)
	for _, n := range sorted {
		fmt.Fprintf(w, "Bus %03d Device %03d: ID %04x:%04x", n.Bus, n.Address, n.VendorID, n.ProductID)
		if s := formatSpeed(n.Speed, n.SpeedLabel); s != "" {
			fmt.Fprintf(w, " (%s)", s)
		}
		if n.Product != "" {
			fmt.Fprintf(w, " %s", n.Product)
		} else {
			fmt.Fprintf(w, " %s", className(n.Class))
		}
		fmt.Fprintln(w)
	}
}

// parseLinuxPortPath decodes a sysfs USB device directory name ("usb1", "1-3",
// "1-3.2.4") into its bus number and hub port path.
func parseLinuxPortPath(name string) (bus uint16, path []uint8, isRoot bool, ok bool) {
	if rest, found := strings.CutPrefix(name, "usb"); found {
		v, err := strconv.ParseUint(rest, 10, 16)
		if err != nil || v == 0 {
			return 0, nil, false, false
		}
		return uint16(v), nil, true, true
	}
	busPart, portPart, found := strings.Cut(name, "-")
	if !found || portPart == "" {
		return 0, nil, false, false
	}
	bv, err := strconv.ParseUint(busPart, 10, 16)
	if err != nil || bv == 0 {
		return 0, nil, false, false
	}
	parts := strings.Split(portPart, ".")
	path = make([]uint8, 0, len(parts))
	for _, p := range parts {
		pv, err := strconv.ParseUint(p, 10, 8)
		if err != nil || pv == 0 {
			return 0, nil, false, false
		}
		path = append(path, uint8(pv))
	}
	return uint16(bv), path, false, true
}

// parseDarwinLocationID decodes macOS IOKit locationID (0xBBPPPPPP: top byte is
// bus number, each subsequent non-zero 4-bit nibble is a 1-based hub port).
func parseDarwinLocationID(locationID uint32) (bus uint16, path []uint8) {
	bus = uint16(locationID >> 24)
	for shift := 20; shift >= 0; shift -= 4 {
		port := uint8((locationID >> shift) & 0x0f)
		if port == 0 {
			break
		}
		path = append(path, port)
	}
	return bus, path
}

func formatSpeed(speed usb.Speed, label string) string {
	if label != "" {
		return label
	}
	switch speed {
	case usb.Low:
		return "1.5M"
	case usb.Full:
		return "12M"
	case usb.High:
		return "480M"
	default:
		return ""
	}
}

func className(code uint8) string {
	switch code {
	case 0x00:
		return "Per-Interface"
	case 0x01:
		return "Audio"
	case 0x02:
		return "Communications"
	case 0x03:
		return "Human Interface Device"
	case 0x05:
		return "Physical"
	case 0x06:
		return "Imaging"
	case 0x07:
		return "Printer"
	case 0x08:
		return "Mass Storage"
	case 0x09:
		return "root_hub/Hub"
	case 0x0a:
		return "CDC Data"
	case 0x0b:
		return "Smart Card"
	case 0x0e:
		return "Video"
	case 0x10:
		return "Audio/Video"
	case 0xdc:
		return "Diagnostic"
	case 0xe0:
		return "Wireless"
	case 0xef:
		return "Miscellaneous"
	case 0xfe:
		return "Application Specific"
	case 0xff:
		return "Vendor Specific"
	default:
		return fmt.Sprintf("0x%02x", code)
	}
}
