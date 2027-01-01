//go:build linux && (amd64 || arm64 || arm)

// echo services a caller-owned vendor-interface FunctionFS mount.
// The deployment owner binds/unbinds it.
//
// CDC is not advertised: the pinned FunctionFS ABI cannot register CDC
// functional descriptors or relocate IAD interface references.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ardnew/softusb/adapters/linux/functionfs"
	"github.com/ardnew/softusb/usb"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	mount := flag.String(
		"mount",
		"",
		"fresh owned FunctionFS mount; empty validates registration only",
	)
	fsOnly := flag.Bool(
		"full-speed-only",
		false,
		"omit High Speed descriptors; parent must also select Full Speed",
	)
	flag.Parse()
	fs := []byte{
		9, 2, 32, 0, 1, 1, 0, 0x80, 50,
		9, 4, 0, 0, 2, 0xff, 0, 0, 0,
		7, 5, 1, 2, 64, 0, 0,
		7, 5, 0x81, 2, 64, 0, 0,
	}
	set := functionfs.DescriptorSet{FullSpeed: fs}
	if !*fsOnly {
		hs := append([]byte(nil), fs...)
		it := usb.NewDescriptorIter(hs[9:])
		for {
			d, ok, c := it.Next()
			if c != usb.OK {
				return c
			}
			if !ok {
				break
			}
			if d.Type == usb.DescriptorEndpoint {
				d.Raw[4], d.Raw[5] = 0, 2
			}
		}
		set.HighSpeed = hs
	}
	image, c := functionfs.Compile(set)
	if c != usb.OK {
		return c
	}
	fmt.Printf(
		"FunctionFS vendor bulk: interfaces=%d endpoints=%d descriptors=%d strings=%d\n",
		image.Interfaces,
		len(image.Endpoints),
		len(image.DescriptorBytes),
		len(image.StringBytes),
	)
	if *mount == "" {
		return nil
	}
	session, err := functionfs.Open(
		*mount,
		functionfs.Options{
			Descriptors:   set,
			Requests:      1,
			TransferBytes: 512,
			ControlBytes:  512,
		},
	)
	if err != nil {
		if session != nil {
			if cleanupErr := session.Close(); cleanupErr != nil {
				err = errors.Join(err, cleanupErr)
			}
		}
		return err
	}
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(interrupts)
	var endpoints [30]functionfs.Endpoint
	var out, in usb.EndpointID
	var buffer [512]byte
	var token usb.Token
	active, output, enabled, unbound, stopping := false, false, false, false, false
	inOffset, inLength := 0, 0
	submit := func(endpoint usb.EndpointID, p []byte, isOUT bool) error {
		next, code := session.Submit(endpoint, p)
		if code != usb.OK {
			return code
		}
		token, active, output = next, true, isOUT
		return nil
	}
	fmt.Println(
		"registered; bind through the deployment owner; unbind before stopping",
	)
	for {
		select {
		case <-interrupts:
			if !stopping {
				stopping, enabled = true, false
				if active {
					if e := session.CancelRequest(token); e != nil {
						return e
					}
				}
			}
		default:
		}
		if _, err = session.Poll(); err != nil {
			return err
		}
		if active {
			completion, code := session.Pool().Peek(token)
			if code == usb.OK {
				active = false
				n, status := completion.Result.Bytes, completion.Result.Status
				if code = session.Pool().Release(token); code != usb.OK {
					return code
				}
				if status != usb.OK {
					fmt.Printf(
						"endpoint stopped: status=%s partial-bytes=%d\n",
						status,
						n,
					)
					enabled = false
				} else if enabled && !stopping {
					if output {
						inLength, inOffset = n, 0
					} else {
						inOffset += n
					}
					if inOffset < inLength {
						if err = submit(
							in,
							buffer[inOffset:inLength],
							false,
						); err != nil {
							return err
						}
					}
				}
			} else if code != usb.InvalidState {
				return code
			}
		}
		for {
			event, e := session.NextEvent()
			if errors.Is(e, syscall.EAGAIN) {
				break
			}
			if errors.Is(e, syscall.EIDRM) {
				continue
			}
			if e != nil {
				return e
			}
			switch event.Kind {
			case functionfs.Bind:
				unbound = false
			case functionfs.Enable:
				unbound = false
				enabled = !stopping
				n, code := session.Endpoints(endpoints[:])
				if code != usb.OK {
					return code
				}
				out, in = usb.EndpointID{}, usb.EndpointID{}
				for _, ep := range endpoints[:n] {
					if ep.Interface != 0 {
						continue
					}
					if ep.ID.Address.Direction() == usb.Out {
						out = ep.ID
					} else {
						in = ep.ID
					}
				}
				if !out.Valid() || !in.Valid() {
					return usb.Malformed
				}
			case functionfs.Disable:
				enabled = false
			case functionfs.Unbind:
				enabled = false
				unbound = true
			case functionfs.Setup:
				// There is no class/vendor control protocol for this bulk-only
				// example.
				if _, e = session.Service(nil); e != nil {
					return e
				}
			}
		}
		if unbound && !active {
			return session.Close()
		}
		if enabled && !active {
			if err = submit(out, buffer[:], true); err != nil {
				return err
			}
		}
		if err = session.Wait(time.Second); err != nil {
			return err
		}
	}
}
