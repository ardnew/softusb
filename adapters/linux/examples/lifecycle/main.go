//go:build linux && (amd64 || arm64)

// lifecycle checks selected native owners without resetting devices or
// detaching
// drivers. Removal mode waits for an operator; it never changes target power.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"syscall"
	"time"

	linux "github.com/ardnew/softusb/adapters/linux"
	"github.com/ardnew/softusb/usb"
)

var limits = linux.Limits{Requests: 4, TransferBytes: 512}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() (err error) {
	bus := flag.Uint("bus", 0, "exact selected USB bus")
	address := flag.Uint(
		"address",
		0,
		"exact kernel USB device number (usbfs node suffix), not a wire address",
	)
	number := flag.Int(
		"interface",
		-1,
		"optional selected interface; no driver detach",
	)
	in := flag.Uint(
		"in",
		0,
		"optional selected IN endpoint for stale-handle admission checks only",
	)
	busy := flag.Bool(
		"expect-busy",
		false,
		"require the selected interface to have a native owner",
	)
	permission := flag.Bool(
		"expect-permission",
		false,
		"require native node access to fail with EACCES/EPERM",
	)
	remove := flag.Bool(
		"remove-reconnect",
		false,
		"wait for stdin after removal and after reconnection on the selected port",
	)
	peerBus := flag.Uint(
		"peer-bus",
		0,
		"optional unrelated peer bus; descriptor reads only",
	)
	peerAddress := flag.Uint(
		"peer-address",
		0,
		"optional peer kernel device number (usbfs node suffix)",
	)
	flag.Parse()
	if *bus == 0 || *bus > 65535 || *address == 0 || *address > 127 ||
		*number < -1 || *number > 63 || *in > 255 ||
		(*busy && *number < 0) || (*in != 0 && (*number < 0 || *busy)) ||
		((*peerBus == 0) != (*peerAddress == 0)) || *peerBus > 65535 || *peerAddress > 127 ||
		(*permission && (*number >= 0 || *remove || *peerBus != 0)) {
		return fmt.Errorf(
			"select exact bus/address and compatible interface, endpoint, peer, and permission options",
		)
	}
	if *in != 0 &&
		(!usb.EndpointAddress(*in).Valid() || usb.EndpointAddress(*in).Direction() != usb.In || usb.EndpointAddress(*in).Number() == 0) {
		return fmt.Errorf("-in requires a nonzero IN endpoint")
	}
	devices, err := linux.Discover()
	if err != nil {
		return err
	}
	info, err := selectNode(devices, *bus, *address)
	if err != nil {
		return err
	}
	h, err := linux.NewHost(2)
	if err != nil {
		return err
	}
	s, err := h.Open(info, limits)
	if *permission {
		if s != nil {
			return errors.Join(
				fmt.Errorf("expected native permission denial, got %v", err),
				s.Close(),
			)
		}
		if !errors.Is(err, syscall.EACCES) && !errors.Is(err, syscall.EPERM) {
			return fmt.Errorf("expected native permission denial, got %v", err)
		}
		fmt.Printf(
			"permission: native open denied: %v; no permission changes\n",
			err,
		)
		return nil
	}
	if err != nil {
		return err
	}
	defer closeSession(s, &err)
	duplicate, duplicateErr := h.Open(info, limits)
	if duplicate != nil {
		return errors.Join(
			fmt.Errorf("duplicate owner admission: %v", duplicateErr),
			duplicate.Close(),
		)
	}
	if !errors.Is(duplicateErr, usb.Busy) {
		return fmt.Errorf("duplicate owner admission: %v", duplicateErr)
	}
	fmt.Println("same owner: duplicate attachment rejected busy")
	retained, err := descriptor(s)
	if err != nil {
		return err
	}
	var peer *linux.Session
	if *peerBus != 0 {
		other, e := selectNode(devices, *peerBus, *peerAddress)
		if e != nil {
			return e
		}
		if other == info {
			return fmt.Errorf("peer must be a different attachment")
		}
		peer, err = h.Open(other, limits)
		if err != nil {
			return err
		}
		defer closeSession(peer, &err)
		if err = readAndRelease(peer); err != nil {
			return err
		}
		fmt.Println("two attachments: independent descriptor I/O")
	}
	var oldEndpoint usb.EndpointID
	if *number >= 0 {
		claim, e := s.ClaimInterface(uint8(*number))
		if *busy {
			if !errors.Is(e, syscall.EBUSY) {
				return fmt.Errorf(
					"expected native busy without detach, got %v",
					e,
				)
			}
			fmt.Println(
				"installed owner: native claim rejected EBUSY; no detach",
			)
		} else {
			if e != nil {
				return e
			}
			if *in != 0 {
				oldEndpoint, err = s.Bind(claim, usb.EndpointAddress(*in))
				if err != nil {
					return err
				}
			}
			competitor, e := linux.NewHost(1)
			if e != nil {
				return e
			}
			second, e := competitor.Open(info, limits)
			if e != nil {
				return e
			}
			defer closeSession(second, &err)
			if _, e = second.ClaimInterface(
				uint8(*number),
			); !errors.Is(
				e,
				syscall.EBUSY,
			) {
				return fmt.Errorf("competing native claim: %v", e)
			}
			if err = readAndRelease(second); err != nil {
				return err
			}
			if err = s.ReleaseInterface(claim); err != nil {
				return err
			}
			if oldEndpoint.Valid() {
				if err = rejectStale(s, oldEndpoint); err != nil {
					return err
				}
			}
			nextClaim, e := second.ClaimInterface(uint8(*number))
			if e != nil {
				return e
			}
			if err = second.ReleaseInterface(nextClaim); err != nil {
				return err
			}
			fmt.Println(
				"native ownership: competing claim busy; descriptor I/O unaffected; release permits another owner",
			)
		}
	}
	if *remove {
		input := bufio.NewReader(os.Stdin)
		fmt.Println("REMOVE: disconnect the selected device, then send newline")
		if _, err = input.ReadString('\n'); err != nil {
			return err
		}
		if _, e := s.Poll(); !errors.Is(e, usb.Disconnected) {
			return fmt.Errorf("removed owner: %v", e)
		}
		if _, c := s.SubmitControl(
			usb.Setup{RequestType: 0x80, Request: 6, Value: 0x0100, Length: 18},
			make([]byte, 18),
		); c != usb.Disconnected {
			return fmt.Errorf("removed owner accepted new control: %v", c)
		}
		if peer != nil {
			if err = readAndRelease(peer); err != nil {
				return err
			}
			fmt.Println(
				"peer: descriptor I/O remains usable after selected removal",
			)
		}
		fmt.Println("removed owner: disconnected; new work rejected")
		fmt.Println(
			"RECONNECT: reconnect on the selected physical port, then send newline",
		)
		if _, err = input.ReadString('\n'); err != nil {
			return err
		}
		devices, err = linux.Discover()
		if err != nil {
			return err
		}
		var replacement linux.DeviceInfo
		found := false
		for _, d := range devices {
			if d.SystemPath == info.SystemPath {
				replacement, found = d, true
				break
			}
		}
		if !found {
			return fmt.Errorf("no successor on selected physical port")
		}
		stale, e := h.Open(info, limits)
		if stale != nil {
			return errors.Join(
				fmt.Errorf("old discovery snapshot after port reuse: %v", e),
				stale.Close(),
			)
		}
		if !errors.Is(e, usb.Stale) {
			return fmt.Errorf("old discovery snapshot after port reuse: %v", e)
		}
		fmt.Printf(
			"port reuse: %03d:%03d -> %03d:%03d; old discovery snapshot rejected\n",
			info.Bus,
			info.Address,
			replacement.Bus,
			replacement.Address,
		)
		info = replacement
	}
	if err = s.Close(); err != nil {
		return err
	}
	if completion, c := s.Pool().
		Peek(retained); c != usb.OK || completion.Result.Status != usb.OK ||
		completion.Result.Bytes != 18 {
		return fmt.Errorf(
			"close lost retained descriptor result: %+v %v",
			completion.Result,
			c,
		)
	}
	if c := s.Pool().Release(retained); c != usb.OK {
		return c
	}
	reopened, err := h.Open(info, limits)
	if err != nil {
		return err
	}
	defer closeSession(reopened, &err)
	if reopened.Attachment().Generation == s.Attachment().Generation {
		return fmt.Errorf("reopen reused attachment generation")
	}
	if oldEndpoint.Valid() {
		if err = rejectStale(reopened, oldEndpoint); err != nil {
			return err
		}
	}
	if err = readAndRelease(reopened); err != nil {
		return err
	}
	if peer != nil {
		if err = readAndRelease(peer); err != nil {
			return err
		}
		fmt.Println("peer: descriptor I/O remains usable after selected reopen")
	}
	fmt.Printf(
		"reopen: generation=%d -> %d; retained result released after close; selected I/O usable\n",
		s.Attachment().Generation,
		reopened.Attachment().Generation,
	)
	return nil
}

func closeSession(s *linux.Session, err *error) {
	*err = errors.Join(*err, s.Close())
}

func selectNode(
	devices []linux.DeviceInfo,
	bus, address uint,
) (linux.DeviceInfo, error) {
	for _, d := range devices {
		if uint(d.Bus) == bus && uint(d.Address) == address {
			return d, nil
		}
	}
	return linux.DeviceInfo{}, fmt.Errorf(
		"selected node %03d:%03d absent",
		bus,
		address,
	)
}

func rejectStale(s *linux.Session, id usb.EndpointID) error {
	if _, c := s.Runtime.Submit(id, make([]byte, 64), 0); c != usb.Stale {
		return fmt.Errorf("released or previous-generation endpoint: %v", c)
	}
	fmt.Println("stale endpoint: rejected before native I/O")
	return nil
}

func readAndRelease(s *linux.Session) error {
	token, err := descriptor(s)
	if err != nil {
		return err
	}
	if c := s.Pool().Release(token); c != usb.OK {
		return c
	}
	return nil
}

func descriptor(s *linux.Session) (usb.Token, error) {
	token, c := s.SubmitControl(
		usb.Setup{RequestType: 0x80, Request: 6, Value: 0x0100, Length: 18},
		make([]byte, 18),
	)
	if c != usb.OK {
		return token, fmt.Errorf(
			"descriptor submit: %v errno=%v",
			c,
			s.LastNativeError(),
		)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		completion, c := s.Pool().Peek(token)
		if c == usb.OK {
			if completion.Result.Status != usb.OK {
				return token, fmt.Errorf(
					"descriptor result: %v cause=%d",
					completion.Result.Status,
					completion.Result.Cause,
				)
			}
			d, code := usb.DecodeDeviceDescriptor(
				completion.Buffer[:completion.Result.Bytes],
			)
			if code != usb.OK || d.VendorID != s.Info().VendorID ||
				d.ProductID != s.Info().ProductID {
				return token, fmt.Errorf(
					"descriptor identity mismatch or decode error: %v",
					code,
				)
			}
			fmt.Printf(
				"descriptor: %03d:%03d %04x:%04x bytes=%d\n",
				s.Info().Bus,
				s.Info().Address,
				d.VendorID,
				d.ProductID,
				completion.Result.Bytes,
			)
			return token, nil
		}
		if c != usb.InvalidState {
			return token, c
		}
		left := time.Until(deadline)
		if left <= 0 {
			return token, fmt.Errorf("descriptor completion deadline exceeded")
		}
		if _, err := s.Wait(left); err != nil {
			return token, err
		}
	}
}
