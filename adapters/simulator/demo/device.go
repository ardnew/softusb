package demo

import (
	"bytes"

	"github.com/ardnew/softusb/adapters/simulator"
	"github.com/ardnew/softusb/host"
	"github.com/ardnew/softusb/usb"
)

// Image returns a full-speed virtual device with bulk, interrupt and ISO
// endpoints. The descriptor values are deliberately fixed for repeatable demos.
func Image() usb.Image { return descriptorImage }

var descriptorImage = func() usb.Image {
	device := []byte{
		18,
		usb.DescriptorDevice,
		0x00,
		0x02,
		0xff,
		0,
		0,
		64,
		0x34,
		0x12,
		0x78,
		0x56,
		0x00,
		0x01,
		0,
		0,
		0,
		1,
	}
	config := []byte{
		9, usb.DescriptorConfiguration, 55, 0, 1, 1, 0, 0x80, 50,
		9, usb.DescriptorInterface, 0, 0, 3, 0xff, 0, 0, 0,
		7, usb.DescriptorEndpoint, 0x01, 0x02, 64, 0, 0,
		7, usb.DescriptorEndpoint, 0x81, 0x02, 64, 0, 0,
		7, usb.DescriptorEndpoint, 0x82, 0x03, 16, 0, 1,
		9, usb.DescriptorInterface, 0, 1, 1, 0xff, 0, 0, 0,
		7, usb.DescriptorEndpoint, 0x03, 0x01, 64, 0, 1,
	}
	return usb.Image{
		Speed:          usb.Full,
		Device:         device,
		Configurations: [][]byte{config},
		Languages:      []byte{4, usb.DescriptorString, 0x09, 0x04},
	}
}()

// Device is the deterministic, protocol-aware demo target. It implements
// distinct endpoint behavior instead of echoing arbitrary bytes.
type Device struct {
	pending       simulator.Event
	queued        bool
	claimed       [256]bool
	alternates    [256]uint8
	configuration uint8
	packetScratch [64]usb.PacketResult
}

func (d *Device) Control(setup usb.Setup, data []byte) (int, usb.Code, int64) {
	if setup.RequestType == 0x80 && setup.Request == 6 && setup.Length > 0 {
		typeID, index := uint8(setup.Value>>8), uint8(setup.Value)
		image := Image()
		var source []byte
		switch typeID {
		case usb.DescriptorDevice:
			source = image.Device
		case usb.DescriptorConfiguration:
			if index == 0 {
				source = image.Configurations[0]
			}
		case usb.DescriptorString:
			if index == 0 {
				source = image.Languages
			}
		}
		if source == nil {
			return 0, usb.Stall, -1
		}
		if len(source) > len(data) {
			source = source[:len(data)]
		}
		copy(data, source)
		return len(source), usb.OK, 0
	}
	if setup.RequestType == 0x00 && setup.Request == 9 && setup.Length == 0 {
		if setup.Value != 0 && setup.Value != 1 {
			return 0, usb.Stall, -2
		}
		d.configuration = uint8(setup.Value)
		clear(d.claimed[:])
		return 0, usb.OK, 0
	}
	if setup.RequestType == 0x80 && setup.Request == 8 && setup.Length == 1 {
		if len(data) != 1 {
			return 0, usb.Malformed, -3
		}
		data[0] = d.configuration
		return 1, usb.OK, 0
	}
	if setup.RequestType == 0x01 && setup.Request == 11 && setup.Length == 0 {
		if d.configuration != 1 || setup.Value > 1 || setup.Index != 0 {
			return 0, usb.Stall, -4
		}
		d.alternates[uint8(setup.Index)] = uint8(setup.Value)
		return 0, usb.OK, 0
	}
	return 0, usb.Stall, -5
}

func (d *Device) Claim(number, alternate uint8) usb.Code {
	if d.configuration != 1 || d.alternates[number] != alternate ||
		d.claimed[number] {
		return usb.InvalidState
	}
	d.claimed[number] = true
	return usb.OK
}

func (d *Device) Release(number, alternate uint8) usb.Code {
	if !d.claimed[number] || d.alternates[number] != alternate {
		return usb.Stale
	}
	d.claimed[number] = false
	return usb.OK
}

func (d *Device) NativeUnits(
	_ usb.EndpointID,
	_, packets int,
) (uint32, usb.Code) {
	return uint32(1 + packets), usb.OK
}

func (d *Device) Submit(
	token usb.Token,
	endpoint usb.EndpointID,
	buffer []byte,
	packets int,
) usb.Code {
	if d.queued {
		return usb.Busy
	}
	var result usb.Result
	switch endpoint.Address {
	case 0x81: // bulk IN: a fixed protocol response
		data := []byte("PONG")
		n := len(data)
		if n > len(buffer) {
			n = len(buffer)
		}
		copy(buffer[:n], data[:n])
		result = usb.Result{Bytes: n, Status: usb.OK}
	case 0x01: // bulk OUT: accept only the demo command word
		if !bytes.Equal(buffer, []byte("DATA")) {
			result = usb.Result{Bytes: 0, Status: usb.Stall, Cause: -10}
		} else {
			result = usb.Result{Bytes: len(buffer), Status: usb.OK}
		}
	case 0x82: // interrupt IN: demonstrate partial bytes with an error status
		data := []byte("EVT")
		n := len(data)
		if n > len(buffer) {
			n = len(buffer)
		}
		copy(buffer[:n], data[:n])
		result = usb.Result{Bytes: n, Status: usb.IOFailure, Cause: -11}
	case 0x03: // isochronous OUT: preserve one outcome per scheduled packet
		if packets == 0 || packets > len(d.packetScratch) ||
			len(buffer)%packets != 0 {
			return usb.Malformed
		}
		mps := len(buffer) / packets
		result.Packets = d.packetScratch[:packets]
		for i := range packets {
			if i == 0 {
				result.Packets[i] = usb.PacketResult{Bytes: mps, Status: usb.OK}
			} else {
				result.Packets[i] = usb.PacketResult{
					Bytes:  mps / 2,
					Status: usb.MissedService,
					Cause:  7,
				}
			}
			result.Bytes += result.Packets[i].Bytes
		}
		result.Status = usb.OK
	default:
		return usb.Unsupported
	}
	d.pending = simulator.Event{
		Kind:   simulator.EventResult,
		Token:  token,
		Result: result,
	}
	d.queued = true
	return usb.OK
}

func (d *Device) Cancel(token usb.Token) usb.Code {
	if !d.queued || d.pending.Token != token {
		return usb.Stale
	}
	return usb.OK
}

func (d *Device) NextEvent() (simulator.Event, bool) {
	if !d.queued {
		return simulator.Event{}, false
	}
	if d.pending.Kind == simulator.EventResult {
		event := d.pending
		d.pending.Kind = simulator.EventRetired
		return event, true
	}
	event := d.pending
	d.pending = simulator.Event{}
	d.queued = false
	return event, true
}

var (
	_ host.Driver                = (*Device)(nil)
	_ simulator.EventSource      = (*Device)(nil)
	_ simulator.ControlForwarder = (*Device)(nil)
	_ simulator.ClaimAuthority   = (*Device)(nil)
)
