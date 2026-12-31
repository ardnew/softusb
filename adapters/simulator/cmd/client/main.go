package main

import (
	"flag"
	"fmt"
	"net"
	"os"

	"github.com/ardnew/softusb/adapters/simulator"
	"github.com/ardnew/softusb/usb"
)

func main() {
	address := flag.String(
		"connect",
		"127.0.0.1:43123",
		"explicit TCP peer (default: loopback)",
	)
	flag.Parse()
	if *address == "" {
		fatal(fmt.Errorf("connect endpoint must be explicit"))
	}
	conn, err := net.Dial("tcp", *address)
	if err != nil {
		fatal(err)
	}
	client, err := simulator.NewClient(conn, simulator.DefaultLimits())
	if err != nil {
		fatal(err)
	}
	defer func() {
		if err := client.Close(); err != nil {
			fatal(err)
		}
	}()
	speed, configuration, err := client.Handshake()
	if err != nil {
		fatal(err)
	}
	fmt.Printf("connected speed=%d configuration=%d\n", speed, configuration)

	var deviceDescriptor [18]byte
	control, err := client.Control(
		usb.Setup{
			RequestType: 0x80,
			Request:     6,
			Value:       uint16(usb.DescriptorDevice) << 8,
			Length:      uint16(len(deviceDescriptor)),
		},
		deviceDescriptor[:],
	)
	if err != nil || control.Status != usb.OK ||
		control.Bytes != len(deviceDescriptor) {
		fatal(
			fmt.Errorf(
				"GET_DESCRIPTOR device: result=%+v err=%v",
				control,
				err,
			),
		)
	}
	var configDescriptor [55]byte
	control, err = client.Control(
		usb.Setup{
			RequestType: 0x80,
			Request:     6,
			Value:       uint16(usb.DescriptorConfiguration) << 8,
			Length:      uint16(len(configDescriptor)),
		},
		configDescriptor[:],
	)
	if err != nil || control.Status != usb.OK ||
		control.Bytes != len(configDescriptor) {
		fatal(
			fmt.Errorf(
				"GET_DESCRIPTOR config: result=%+v err=%v",
				control,
				err,
			),
		)
	}
	control, err = client.Control(
		usb.Setup{RequestType: 0, Request: 9, Value: 1},
		nil,
	)
	if err != nil || control.Status != usb.OK {
		fatal(fmt.Errorf("SET_CONFIGURATION: result=%+v err=%v", control, err))
	}

	claimed, status, err := client.Claim(0, 0)
	if err != nil || status != usb.OK {
		fatal(fmt.Errorf("claim: status=%v err=%v", status, err))
	}
	bulkOut := find(claimed.Endpoints, 0x01)
	bulkIn := find(claimed.Endpoints, 0x81)
	interruptIn := find(claimed.Endpoints, 0x82)
	if !bulkOut.Valid() || !bulkIn.Valid() || !interruptIn.Valid() {
		fatal(fmt.Errorf("configured demo endpoints missing"))
	}

	out := []byte("DATA")
	submission, err := client.SubmitTransfer(bulkOut, out, 0)
	if err != nil || !submission.Accepted {
		fatal(fmt.Errorf("bulk OUT acceptance=%+v err=%v", submission, err))
	}
	result, err := client.WaitTransfer(submission.Sequence, nil)
	if err != nil || result.Status != usb.OK || result.Bytes != len(out) {
		fatal(fmt.Errorf("bulk OUT result=%+v err=%v", result, err))
	}

	in := make([]byte, 16)
	submission, err = client.SubmitTransfer(bulkIn, in, 0)
	if err != nil || !submission.Accepted {
		fatal(fmt.Errorf("bulk IN acceptance=%+v err=%v", submission, err))
	}
	result, err = client.WaitTransfer(submission.Sequence, nil)
	if err != nil || result.Status != usb.OK ||
		string(in[:result.Bytes]) != "PONG" {
		fatal(
			fmt.Errorf(
				"bulk IN result=%+v data=%q err=%v",
				result,
				in[:result.Bytes],
				err,
			),
		)
	}
	fmt.Printf("bulk IN: %q (%d bytes)\n", in[:result.Bytes], result.Bytes)

	interrupt := make([]byte, 8)
	submission, err = client.SubmitTransfer(interruptIn, interrupt, 0)
	if err != nil || !submission.Accepted {
		fatal(fmt.Errorf("interrupt IN acceptance=%+v err=%v", submission, err))
	}
	result, err = client.WaitTransfer(submission.Sequence, nil)
	if err != nil || result.Status != usb.IOFailure || result.Bytes != 3 ||
		string(interrupt[:result.Bytes]) != "EVT" {
		fatal(
			fmt.Errorf(
				"interrupt IN partial result=%+v data=%q err=%v",
				result,
				interrupt[:result.Bytes],
				err,
			),
		)
	}
	fmt.Printf(
		"interrupt IN: %q status=%s cause=%d\n",
		interrupt[:result.Bytes],
		result.Status,
		result.Cause,
	)

	cancel, err := client.SubmitTransfer(bulkIn, make([]byte, 4), 0)
	if err != nil || !cancel.Accepted {
		fatal(fmt.Errorf("cancel test acceptance=%+v err=%v", cancel, err))
	}
	cancelStatus, err := client.CancelTransfer(cancel.Sequence)
	if err != nil {
		fatal(
			fmt.Errorf(
				"cancel acknowledgement status=%v err=%v",
				cancelStatus,
				err,
			),
		)
	}
	cancelResult, err := client.WaitTransfer(cancel.Sequence, nil)
	if err != nil || cancelResult.Status != usb.OK || cancelResult.Bytes != 4 ||
		(cancelStatus == usb.OK && !cancelResult.StopRequested) {
		fatal(
			fmt.Errorf(
				"normal completion/cancel race ack=%v result=%+v err=%v",
				cancelStatus,
				cancelResult,
				err,
			),
		)
	}
	fmt.Printf(
		"cancel race: native result=%s bytes=%d stop-requested=%t\n",
		cancelResult.Status,
		cancelResult.Bytes,
		cancelResult.StopRequested,
	)

	if status, err = client.Release(
		claimed.Handle,
	); err != nil ||
		status != usb.OK {
		fatal(fmt.Errorf("release alt0: status=%v err=%v", status, err))
	}
	control, err = client.Control(
		usb.Setup{RequestType: 1, Request: 11, Value: 1},
		nil,
	)
	if err != nil || control.Status != usb.OK {
		fatal(fmt.Errorf("SET_INTERFACE alt1: result=%+v err=%v", control, err))
	}
	isoClaim, status, err := client.Claim(0, 1)
	if err != nil || status != usb.OK {
		fatal(fmt.Errorf("claim alt1: status=%v err=%v", status, err))
	}
	isoOut := find(isoClaim.Endpoints, 0x03)
	if !isoOut.Valid() {
		fatal(fmt.Errorf("alternate setting 1 has no ISO endpoint"))
	}
	isoSubmission, err := client.SubmitTransfer(isoOut, make([]byte, 2*64), 2)
	if err != nil || !isoSubmission.Accepted {
		fatal(fmt.Errorf("ISO OUT acceptance=%+v err=%v", isoSubmission, err))
	}
	packetResults := make([]usb.PacketResult, 2)
	result, err = client.WaitTransfer(isoSubmission.Sequence, packetResults)
	if err != nil || result.Bytes != 96 || len(result.Packets) != 2 ||
		packetResults[0].Status != usb.OK ||
		packetResults[1].Status != usb.MissedService {
		fatal(
			fmt.Errorf(
				"ISO OUT result=%+v packets=%+v err=%v",
				result,
				packetResults,
				err,
			),
		)
	}
	fmt.Printf(
		"ISO OUT: packet statuses=%v,%v bytes=%d\n",
		packetResults[0].Status,
		packetResults[1].Status,
		result.Bytes,
	)
	if status, err = client.Release(
		isoClaim.Handle,
	); err != nil ||
		status != usb.OK {
		fatal(fmt.Errorf("release alt1: status=%v err=%v", status, err))
	}
	control, err = client.Control(
		usb.Setup{RequestType: 1, Request: 11, Value: 0},
		nil,
	)
	if err != nil || control.Status != usb.OK {
		fatal(fmt.Errorf("SET_INTERFACE alt0: result=%+v err=%v", control, err))
	}
	stale, err := client.SubmitTransfer(bulkIn, make([]byte, 4), 0)
	if err != nil || stale.Accepted || stale.Status != usb.Stale {
		fatal(
			fmt.Errorf(
				"stale interface handle accepted=%+v err=%v",
				stale,
				err,
			),
		)
	}
	fmt.Printf("stale endpoint rejected: %s\n", stale.Status)

	control, err = client.Control(
		usb.Setup{RequestType: 0, Request: 9, Value: 1},
		nil,
	)
	if err != nil || control.Status != usb.OK {
		fatal(fmt.Errorf("reconfigure: result=%+v err=%v", control, err))
	}
	stale, err = client.SubmitTransfer(bulkIn, make([]byte, 4), 0)
	if err != nil || stale.Accepted || stale.Status != usb.Stale {
		fatal(
			fmt.Errorf(
				"stale configuration handle accepted=%+v err=%v",
				stale,
				err,
			),
		)
	}
	claimed, status, err = client.Claim(0, 0)
	if err != nil || status != usb.OK {
		fatal(
			fmt.Errorf(
				"re-claim for disconnect drain: status=%v err=%v",
				status,
				err,
			),
		)
	}
	bulkIn = find(claimed.Endpoints, 0x81)
	submission, err = client.SubmitTransfer(bulkIn, make([]byte, 4), 0)
	if err != nil || !submission.Accepted {
		fatal(
			fmt.Errorf(
				"disconnect drain setup accepted=%+v err=%v",
				submission,
				err,
			),
		)
	}
	if err := client.Close(); err != nil {
		fatal(fmt.Errorf("disconnect drain: %v", err))
	}
	fmt.Println("disconnect drained after accepted transfer")
}

func find(
	endpoints []usb.EndpointID,
	address usb.EndpointAddress,
) usb.EndpointID {
	for i := range endpoints {
		if endpoints[i].Address == address {
			return endpoints[i]
		}
	}
	return usb.EndpointID{}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
