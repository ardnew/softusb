package main

import (
	"flag"
	"fmt"
	"net"
	"os"

	"github.com/ardnew/softusb/adapters/simulator"
	"github.com/ardnew/softusb/adapters/simulator/demo"
)

func main() {
	listen := flag.String(
		"listen",
		"127.0.0.1:43123",
		"explicit TCP listen endpoint (default: loopback)",
	)
	flag.Parse()
	if *listen == "" {
		fmt.Fprintln(os.Stderr, "listen endpoint must be explicit")
		os.Exit(2)
	}
	device := &demo.Device{}
	server, err := simulator.NewServer(simulator.ServerConfig{
		Image:   demo.Image(),
		Driver:  device,
		Events:  device,
		Control: device,
		Claims:  device,
		Limits:  simulator.DefaultLimits(),
	})
	if err != nil {
		fatal(err)
	}
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		fatal(err)
	}
	defer func() {
		if err := listener.Close(); err != nil {
			fatal(err)
		}
	}()
	fmt.Printf("simulator listening on %s\n", listener.Addr())
	if err := server.Serve(listener); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
