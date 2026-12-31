// Command usbtopo prints a cross-platform USB device topology tree (similar to
// lsusb -t) using SoftUSB's read-only host discovery on Linux, macOS, and Windows.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
)

func main() {
	flat := flag.Bool("list", false, "print a flat lsusb-style device list instead of a tree")
	verbose := flag.Bool("v", false, "dump raw descriptors, decoded strings, and run usb-lint checks")
	filterSpec := flag.String("d", "", "filter devices by [vid]:[pid] in hex (e.g. 1d50:615b, 1d50:, :615b)")
	asJSON := flag.Bool("json", false, "print topology as JSON")
	flag.Parse()

	filter, err := ParseDeviceFilter(*filterSpec)
	if err != nil {
		fmt.Fprintf(os.Stderr, "usbtopo: %v\n", err)
		os.Exit(2)
	}

	nodes, err := collectNodes(*verbose)
	if err != nil && len(nodes) == 0 {
		fmt.Fprintf(os.Stderr, "usbtopo: %v\n", err)
		os.Exit(1)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "usbtopo: warning: %v\n", err)
	}
	if *verbose {
		for i := range nodes {
			nodes[i].Lint = LintNode(&nodes[i])
		}
	}

	switch {
	case *asJSON:
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(FilterTree(BuildTree(nodes), filter)); err != nil {
			fmt.Fprintf(os.Stderr, "usbtopo: %v\n", err)
			os.Exit(1)
		}
	case *flat:
		RenderList(os.Stdout, FilterNodes(nodes, filter))
	case *verbose:
		RenderVerbose(os.Stdout, FilterTree(BuildTree(nodes), filter))
	default:
		RenderTree(os.Stdout, FilterTree(BuildTree(nodes), filter))
	}
}
