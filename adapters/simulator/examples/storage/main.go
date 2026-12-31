package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"

	"github.com/ardnew/softusb/adapters/simulator"
	"github.com/ardnew/softusb/class/bot"
	"github.com/ardnew/softusb/class/scsi"
	"github.com/ardnew/softusb/usb"
)

func main() {
	mode := flag.String("mode", "client", "client or server")
	address := flag.String(
		"address",
		"127.0.0.1:43124",
		"explicit TCP peer/listen endpoint; unauthenticated, trusted peers only",
	)
	image := flag.String(
		"image",
		"",
		"server: existing image, opened read-only",
	)
	scratch := flag.Bool(
		"scratch",
		false,
		"server: create a disposable writable 4 KiB temporary file instead",
	)
	writeDemo := flag.Bool(
		"write-demo",
		false,
		"client: explicitly overwrite LUN 0 block 1 with a verification pattern",
	)
	flag.Parse()
	var err error
	switch *mode {
	case "server":
		err = serveStorage(*address, *image, *scratch)
	case "client":
		err = useStorage(*address, *writeDemo)
	default:
		err = fmt.Errorf("unknown mode %q", *mode)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func serveStorage(address, image string, scratch bool) (result error) {
	if address == "" || image != "" && scratch {
		return fmt.Errorf(
			"explicit address and at most one of -image/-scratch required",
		)
	}
	var media scsi.Media
	if scratch {
		f, err := os.CreateTemp("", "softusb-storage-*.img")
		if err != nil {
			return err
		}
		name := f.Name()
		defer func() { result = errors.Join(result, os.Remove(name)) }()
		if err = f.Truncate(4096); err != nil {
			return errors.Join(err, f.Close())
		}
		if err = f.Close(); err != nil {
			return err
		}
		file, err := scsi.OpenWritableFileMedia(name, 512)
		if err != nil {
			return err
		}
		defer func() { result = errors.Join(result, file.Close()) }()
		media = file
	} else if image != "" {
		file, err := scsi.OpenFileMedia(image, 512)
		if err != nil {
			return err
		}
		defer func() { result = errors.Join(result, file.Close()) }()
		media = file
	} else {
		memory, err := scsi.NewMemoryMedia(make([]byte, 4096), 512)
		if err != nil {
			return err
		}
		media = memory
	}
	readOnly, err := scsi.NewMemoryMedia(make([]byte, 2048), 512)
	if err != nil {
		return err
	}
	commands, err := scsi.New(
		scsi.Identity{
			Vendor:   "SOFTUSB",
			Product:  "SIMULATED DISK",
			Revision: "0001",
		},
		scsi.LUN{
			Media:  media,
			Serial: "simulation-0",
		},
		scsi.LUN{Media: readOnly, Serial: "simulation-1"},
	)
	if err != nil {
		return err
	}
	target, c := newStorageTarget(commands, 1)
	if c != usb.OK {
		return fmt.Errorf("storage target: %v", c)
	}
	server, err := simulator.NewServer(
		simulator.ServerConfig{
			Image:   target.image,
			Driver:  target,
			Events:  target,
			Control: target,
			Claims:  target,
			Limits:  simulator.DefaultLimits(),
		},
	)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, listener.Close()) }()
	fmt.Printf(
		"storage simulator listening on %s; LUNs=2 writable-LUN0=%v\n",
		listener.Addr(),
		media.Writable(),
	)
	// One client/session; normal return closes/removes owned scratch media.
	conn, err := listener.Accept()
	if err != nil {
		return err
	}
	return server.ServeConn(conn)
}

type remoteBOT struct {
	client  *simulator.Client
	in, out usb.EndpointID
	failure error
}

func (l *remoteBOT) Transfer(
	direction bot.Direction,
	buffer []byte,
) (usb.Result, usb.Code) {
	endpoint := l.out
	if direction == bot.DataIn {
		endpoint = l.in
	}
	accepted, err := l.client.SubmitTransfer(endpoint, buffer, 0)
	if err != nil {
		l.failure = err
		return usb.Result{}, usb.Disconnected
	}
	if !accepted.Accepted {
		return usb.Result{}, accepted.Status
	}
	result, err := l.client.WaitTransfer(accepted.Sequence, nil)
	if err != nil {
		l.failure = err
		return usb.Result{}, usb.Disconnected
	}
	return usb.Result{
		Bytes:  result.Bytes,
		Status: result.Status,
		Cause:  result.Cause,
	}, usb.OK
}

func (l *remoteBOT) control(setup usb.Setup) usb.Code {
	if l.failure != nil {
		return usb.Disconnected
	}
	result, err := l.client.Control(setup, nil)
	if err != nil {
		l.failure = err
		return usb.Disconnected
	}
	return result.Status
}

func (l *remoteBOT) Reset() usb.Code { return l.control(usb.Setup{RequestType: 0x21, Request: 0xff}) }

func (l *remoteBOT) ClearHalt(direction bot.Direction) usb.Code {
	address := uint16(0x01)
	if direction == bot.DataIn {
		address = 0x81
	}
	return l.control(usb.Setup{RequestType: 0x02, Request: 1, Index: address})
}

func useStorage(address string, writeDemo bool) (result error) {
	conn, err := net.Dial("tcp", address)
	if err != nil {
		return err
	}
	client, err := simulator.NewClient(conn, simulator.DefaultLimits())
	if err != nil {
		return errors.Join(err, conn.Close())
	}
	defer func() { result = errors.Join(result, client.Close()) }()
	if _, _, err = client.Handshake(); err != nil {
		return err
	}
	control := func(s usb.Setup, b []byte) error {
		result, e := client.Control(s, b)
		if e != nil {
			return e
		}
		if result.Status != usb.OK {
			return fmt.Errorf("control %+v: %v", s, result.Status)
		}
		return nil
	}
	var descriptor [32]byte
	if err = control(
		usb.Setup{RequestType: 0x80, Request: 6, Value: 0x200, Length: 32},
		descriptor[:],
	); err != nil {
		return err
	}
	if descriptor[14] != 8 || descriptor[15] != 6 || descriptor[16] != 0x50 {
		return fmt.Errorf("peer is not the advertised SCSI BOT profile")
	}
	if err = control(usb.Setup{Request: 5, Value: 1}, nil); err != nil {
		return err
	}
	if err = control(usb.Setup{Request: 9, Value: 1}, nil); err != nil {
		return err
	}
	var maxLUN [1]byte
	if err = control(
		usb.Setup{RequestType: 0xa1, Request: 0xfe, Length: 1},
		maxLUN[:],
	); err != nil {
		return err
	}
	claims, status, err := client.Claim(0, 0)
	if err != nil {
		return err
	}
	if status != usb.OK {
		return fmt.Errorf("claim: %v", status)
	}
	link := remoteBOT{client: client}
	for _, ep := range claims.Endpoints {
		switch ep.Address {
		case 0x81:
			link.in = ep
		case 0x01:
			link.out = ep
		}
	}
	if !link.in.Valid() || !link.out.Valid() {
		return fmt.Errorf("BOT bulk pair missing")
	}
	var host bot.Client
	if c := host.Init(&link, maxLUN[0]); c != usb.OK {
		return fmt.Errorf("BOT host: %v", c)
	}
	execute := func(lun uint8, direction bot.Direction, cdb, payload []byte, want bot.Status) (bot.CommandResult, error) {
		result, c := host.Execute(lun, direction, cdb, payload)
		if c != usb.OK || result.Status != want {
			return result, fmt.Errorf(
				"LUN %d CDB %02x: transport=%v CSW=%+v network=%v",
				lun,
				cdb[0],
				c,
				result,
				link.failure,
			)
		}
		return result, nil
	}
	for lun := uint8(0); lun <= maxLUN[0]; lun++ {
		var inquiry [36]byte
		if _, err = execute(
			lun,
			bot.DataIn,
			[]byte{0x12, 0, 0, 0, 36, 0},
			inquiry[:],
			bot.Passed,
		); err != nil {
			return err
		}
		var capacity [8]byte
		if _, err = execute(
			lun,
			bot.DataIn,
			[]byte{0x25, 0, 0, 0, 0, 0, 0, 0, 0, 0},
			capacity[:],
			bot.Passed,
		); err != nil {
			return err
		}
		fmt.Printf(
			"LUN %d: %s blocks=%d block-size=%d\n",
			lun,
			inquiry[8:32],
			uint64(binary.BigEndian.Uint32(capacity[:4]))+1,
			binary.BigEndian.Uint32(capacity[4:]),
		)
	}
	var luns [24]byte
	if _, err = execute(
		0,
		bot.DataIn,
		[]byte{0xa0, 0, 0, 0, 0, 0, 0, 0, 0, 24, 0, 0},
		luns[:],
		bot.Passed,
	); err != nil {
		return err
	}
	if binary.BigEndian.Uint32(luns[:4]) != 16 || luns[17] != 1 {
		return fmt.Errorf("REPORT LUNS: %x", luns)
	}
	var block [512]byte
	read := []byte{0x28, 0, 0, 0, 0, 1, 0, 0, 1, 0}
	if _, err = execute(0, bot.DataIn, read, block[:], bot.Passed); err != nil {
		return err
	}
	if writeDemo {
		for i := range block {
			block[i] = byte(i ^ 0x5a)
		}
		if _, err = execute(
			0,
			bot.DataOut,
			[]byte{0x2a, 0, 0, 0, 0, 1, 0, 0, 1, 0},
			block[:],
			bot.Passed,
		); err != nil {
			return err
		}
		if _, err = execute(
			0,
			bot.DataNone,
			[]byte{0x35, 0, 0, 0, 0, 0, 0, 0, 0, 0},
			nil,
			bot.Passed,
		); err != nil {
			return err
		}
		var observed [512]byte
		if _, err = execute(
			0,
			bot.DataIn,
			read,
			observed[:],
			bot.Passed,
		); err != nil {
			return err
		}
		if !bytes.Equal(block[:], observed[:]) {
			return fmt.Errorf("WRITE/readback differs")
		}
		fmt.Println(
			"explicit LUN 0 WRITE(10), SYNCHRONIZE CACHE(10), READ(10) verified",
		)
		// A write to the always-read-only LUN must fail at SCSI, not as a fake
		// transport success. BOT accepts/discards the OUT data and reports
		// residue.
		result, err := execute(
			1,
			bot.DataOut,
			[]byte{0x2a, 0, 0, 0, 0, 0, 0, 0, 1, 0},
			block[:],
			bot.Failed,
		)
		if err != nil {
			return err
		}
		if result.Residue != 512 {
			return fmt.Errorf("read-only WRITE residue=%d", result.Residue)
		}
		var sense [18]byte
		if _, err = execute(
			1,
			bot.DataIn,
			[]byte{3, 0, 0, 0, 18, 0},
			sense[:],
			bot.Passed,
		); err != nil {
			return err
		}
		if sense[2]&15 != 7 || sense[12] != 0x27 {
			return fmt.Errorf("write-protect sense: %x", sense)
		}
		fmt.Println(
			"read-only LUN 1 WRITE rejection, residue and sense verified",
		)
	}
	// Host requests no data for READ CAPACITY: mandatory BOT phase recovery.
	if _, err = execute(
		0,
		bot.DataNone,
		[]byte{0x25, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		nil,
		bot.PhaseError,
	); err != nil {
		return err
	}
	if _, err = execute(
		0,
		bot.DataNone,
		[]byte{0, 0, 0, 0, 0, 0},
		nil,
		bot.Passed,
	); err != nil {
		return err
	}
	fmt.Println(
		"REPORT LUNS and phase-error Reset/Clear-IN/Clear-OUT recovery verified",
	)
	status, err = client.Release(claims.Handle)
	if err != nil {
		return err
	}
	if status != usb.OK {
		return fmt.Errorf("release: %v", status)
	}
	return nil
}
