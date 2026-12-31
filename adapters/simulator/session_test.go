package simulator_test

import (
	"net"
	"testing"
	"time"

	"github.com/ardnew/softusb/adapters/simulator"
	"github.com/ardnew/softusb/adapters/simulator/demo"
	"github.com/ardnew/softusb/usb"
)

func TestSessionControlClaimsTransfersAndDrain(t *testing.T) {
	device := &demo.Device{}
	limits := simulator.DefaultLimits()
	limits.PollInterval = 20 * time.Millisecond
	server, err := simulator.NewServer(simulator.ServerConfig{
		Image:   demo.Image(),
		Driver:  device,
		Events:  device,
		Control: device,
		Claims:  device,
		Limits:  limits,
	})
	if err != nil {
		t.Fatal(err)
	}
	serverConn, clientConn := net.Pipe()
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.ServeConn(serverConn) }()
	client, err := simulator.NewClient(clientConn, limits)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	speed, configuration, err := client.Handshake()
	if err != nil || speed != usb.Full || configuration != 0 {
		t.Fatalf("handshake = (%v, %d, %v)", speed, configuration, err)
	}
	var descriptor [18]byte
	control, err := client.Control(
		usb.Setup{
			RequestType: 0x80,
			Request:     6,
			Value:       uint16(usb.DescriptorDevice) << 8,
			Length:      18,
		},
		descriptor[:],
	)
	if err != nil || control.Status != usb.OK ||
		control.Bytes != len(descriptor) ||
		descriptor[1] != usb.DescriptorDevice {
		t.Fatalf("device descriptor result=%+v err=%v", control, err)
	}
	control, err = client.Control(
		usb.Setup{RequestType: 0, Request: 9, Value: 1},
		nil,
	)
	if err != nil || control.Status != usb.OK {
		t.Fatalf("SET_CONFIGURATION=%+v err=%v", control, err)
	}
	claim, status, err := client.Claim(0, 0)
	if err != nil || status != usb.OK {
		t.Fatalf("Claim=%v err=%v", status, err)
	}
	bulkOut := endpoint(t, claim.Endpoints, 0x01)
	bulkIn := endpoint(t, claim.Endpoints, 0x81)
	interruptIn := endpoint(t, claim.Endpoints, 0x82)
	transfer := func(id usb.EndpointID, data []byte, packets int, packetResults []usb.PacketResult) simulator.TransferResult {
		t.Helper()
		submission, err := client.SubmitTransfer(id, data, uint16(packets))
		if err != nil || !submission.Accepted {
			t.Fatalf("submit accepted=%+v err=%v", submission, err)
		}
		result, err := client.WaitTransfer(submission.Sequence, packetResults)
		if err != nil {
			select {
			case serverErr := <-serverDone:
				t.Fatalf(
					"WaitTransfer endpoint=%+v: %v (server: %v)",
					id,
					err,
					serverErr,
				)
			default:
				t.Fatalf("WaitTransfer endpoint=%+v: %v", id, err)
			}
		}
		return result
	}
	if r := transfer(
		bulkOut,
		[]byte("DATA"),
		0,
		nil,
	); r.Status != usb.OK ||
		r.Bytes != 4 {
		t.Fatalf("bulk OUT=%+v", r)
	}
	in := make([]byte, 8)
	if r := transfer(
		bulkIn,
		in,
		0,
		nil,
	); r.Status != usb.OK ||
		string(in[:r.Bytes]) != "PONG" {
		t.Fatalf("bulk IN=%+v data=%q", r, in)
	}
	partial := make([]byte, 8)
	if r := transfer(
		interruptIn,
		partial,
		0,
		nil,
	); r.Status != usb.IOFailure || r.Bytes != 3 ||
		string(partial[:r.Bytes]) != "EVT" {
		t.Fatalf("interrupt=%+v data=%q", r, partial)
	}

	cancel, err := client.SubmitTransfer(bulkIn, make([]byte, 4), 0)
	if err != nil || !cancel.Accepted {
		t.Fatalf("cancel transfer accepted=%+v err=%v", cancel, err)
	}
	ack, err := client.CancelTransfer(cancel.Sequence)
	if err != nil ||
		(ack != usb.OK && ack != usb.Stale && ack != usb.InvalidState) {
		t.Fatalf("cancel ack=%v err=%v", ack, err)
	}
	terminal, err := client.WaitTransfer(cancel.Sequence, nil)
	if err != nil ||
		(terminal.Status != usb.Cancelled && terminal.Status != usb.OK) {
		t.Fatalf("cancel terminal=%+v err=%v", terminal, err)
	}

	if status, err := client.Release(
		claim.Handle,
	); err != nil ||
		status != usb.OK {
		t.Fatalf("Release=%v err=%v", status, err)
	}
	control, err = client.Control(
		usb.Setup{RequestType: 1, Request: 11, Value: 1},
		nil,
	)
	if err != nil || control.Status != usb.OK {
		t.Fatalf("SET_INTERFACE alt1=%+v err=%v", control, err)
	}
	claim, status, err = client.Claim(0, 1)
	if err != nil || status != usb.OK {
		t.Fatalf("alt1 Claim=%v err=%v", status, err)
	}
	iso := endpoint(t, claim.Endpoints, 0x03)
	packets := make([]usb.PacketResult, 2)
	isoResult := transfer(iso, make([]byte, 128), 2, packets)
	if isoResult.Bytes != 96 || len(isoResult.Packets) != 2 ||
		packets[0].Status != usb.OK ||
		packets[1].Status != usb.MissedService {
		t.Fatalf("ISO terminal=%+v packets=%+v", isoResult, packets)
	}
	if status, err := client.Release(
		claim.Handle,
	); err != nil ||
		status != usb.OK {
		t.Fatalf("alt1 Release=%v err=%v", status, err)
	}
	control, err = client.Control(
		usb.Setup{RequestType: 1, Request: 11, Value: 0},
		nil,
	)
	if err != nil || control.Status != usb.OK {
		t.Fatalf("SET_INTERFACE alt0=%+v err=%v", control, err)
	}
	stale, err := client.SubmitTransfer(bulkIn, make([]byte, 4), 0)
	if err != nil || stale.Accepted || stale.Status != usb.Stale {
		t.Fatalf("stale endpoint=%+v err=%v", stale, err)
	}
	claim, status, err = client.Claim(0, 0)
	if err != nil || status != usb.OK {
		t.Fatalf("alt0 re-Claim=%v err=%v", status, err)
	}
	bulkIn = endpoint(t, claim.Endpoints, 0x81)
	submission, err := client.SubmitTransfer(bulkIn, make([]byte, 4), 0)
	if err != nil || !submission.Accepted {
		t.Fatalf("disconnect setup accepted=%+v err=%v", submission, err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("disconnect drain: %v", err)
	}
	if err := <-serverDone; err != nil {
		t.Fatalf("server drain: %v", err)
	}
}

func endpoint(
	t *testing.T,
	endpoints []usb.EndpointID,
	address usb.EndpointAddress,
) usb.EndpointID {
	t.Helper()
	for i := range endpoints {
		if endpoints[i].Address == address {
			return endpoints[i]
		}
	}
	t.Fatalf("endpoint 0x%02x not claimed", uint8(address))
	return usb.EndpointID{}
}
