//go:build js && wasm

package main

import (
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall/js"

	"github.com/ardnew/softusb/adapters/webusb"
	"github.com/ardnew/softusb/host"
	"github.com/ardnew/softusb/usb"
)

const maxISOPackets = 32

var (
	usbHost *webusb.Host

	// Paired device state (owned by main goroutine).
	pairedID      webusb.DeviceID
	pairedSummary webusb.DeviceSummary
	targets       []Target

	running  atomic.Bool
	stopFlag atomic.Bool

	// DOM handles.
	elStatus  js.Value
	elDevice  js.Value
	elVID     js.Value
	elMode    js.Value
	elQD      js.Value
	elQDVal   js.Value
	elPayload js.Value
	elDur     js.Value
	elPair    js.Value
	elStart   js.Value
	elStop    js.Value
	elDash    js.Value
)

func doc(id string) js.Value {
	return js.Global().Get("document").Call("getElementById", id)
}

func perfNow() float64 {
	return js.Global().Get("performance").Call("now").Float()
}

func setStatus(msg string, isErr bool) {
	elStatus.Set("textContent", msg)
	if isErr {
		elStatus.Get("classList").Call("add", "err")
	} else {
		elStatus.Get("classList").Call("remove", "err")
	}
}

func main() {
	elStatus = doc("status")
	elDevice = doc("device-info")
	elVID = doc("vid")
	elMode = doc("mode")
	elQD = doc("qd")
	elQDVal = doc("qd-val")
	elPayload = doc("payload")
	elDur = doc("duration")
	elPair = doc("pair")
	elStart = doc("start")
	elStop = doc("stop")
	elDash = doc("dash")

	var err error
	usbHost, err = webusb.NewHost(webusb.Options{})
	if err != nil {
		setStatus("WebUSB unavailable: "+err.Error(), true)
		return
	}

	pairCh := make(chan struct{}, 1)
	startCh := make(chan struct{}, 1)

	onPair := js.FuncOf(func(js.Value, []js.Value) any {
		if running.Load() {
			return nil
		}
		select {
		case pairCh <- struct{}{}:
		default:
		}
		return nil
	})
	defer onPair.Release()

	onStart := js.FuncOf(func(js.Value, []js.Value) any {
		if running.Load() || len(targets) == 0 {
			return nil
		}
		select {
		case startCh <- struct{}{}:
		default:
		}
		return nil
	})
	defer onStart.Release()

	onStop := js.FuncOf(func(js.Value, []js.Value) any {
		stopFlag.Store(true)
		elStop.Set("disabled", true)
		return nil
	})
	defer onStop.Release()

	onQD := js.FuncOf(func(js.Value, []js.Value) any {
		elQDVal.Set("textContent", elQD.Get("value").String())
		return nil
	})
	defer onQD.Release()

	elPair.Call("addEventListener", "click", onPair)
	elStart.Call("addEventListener", "click", onStart)
	elStop.Call("addEventListener", "click", onStop)
	elQD.Call("addEventListener", "input", onQD)

	setStatus("Ready. Click Pair Device to select a USB target.", false)
	js.Global().Get("window").Set("__softusbBenchReady", true)

	for {
		select {
		case <-pairCh:
			handlePair()
		case <-startCh:
			handleRun()
		}
	}
}

func parseVIDFilter(raw string) ([]webusb.DeviceFilter, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	s = strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X")
	v, err := strconv.ParseUint(s, 16, 16)
	if err != nil {
		return nil, fmt.Errorf("invalid hex Vendor ID %q", raw)
	}
	return []webusb.DeviceFilter{{VendorID: uint16(v), HasVendorID: true}}, nil
}

func handlePair() {
	filters, err := parseVIDFilter(elVID.Get("value").String())
	if err != nil {
		setStatus(err.Error(), true)
		return
	}
	elPair.Set("disabled", true)
	defer elPair.Set("disabled", false)
	setStatus("Waiting for browser USB permission dialog…", false)

	info, err := usbHost.RequestDevice(filters)
	if err != nil {
		setStatus("Pairing failed: "+err.Error(), true)
		return
	}

	// Open briefly to inspect active configuration and discover Bulk/ISO targets.
	sess, err := usbHost.Open(info.ID, webusb.SessionOptions{
		MaxTransfers:  1,
		MaxIsoPackets: 0,
	})
	if err != nil {
		setStatus("Open failed: "+err.Error(), true)
		return
	}
	rawCfg := readConfigDescriptor(sess)
	speed := sess.Speed()
	_ = sess.Close()

	if len(rawCfg) < 9 {
		setStatus("Could not read configuration descriptor from device.", true)
		return
	}
	cfgView, code := usb.ParseConfig(rawCfg, speed)
	if code != usb.OK {
		setStatus(fmt.Sprintf("Config descriptor parse failed: %v", code), true)
		return
	}

	summary, _ := usbHost.Inspect(info.ID)
	targets = DiscoverTargets(cfgView)
	pairedID = info.ID
	pairedSummary = summary

	elMode.Set("innerHTML", "")
	for i, t := range targets {
		opt := js.Global().Get("document").Call("createElement", "option")
		opt.Set("value", strconv.Itoa(i))
		opt.Set("textContent", t.Label())
		elMode.Call("appendChild", opt)
	}

	elDevice.Set("textContent", fmt.Sprintf("Device #%d — %04x:%04x %s %s (%d mode(s))",
		summary.ID, summary.VendorID, summary.ProductID, summary.Manufacturer, summary.Product, len(targets)))

	if len(targets) == 0 {
		elStart.Set("disabled", true)
		setStatus("Paired device has no Bulk or Isochronous endpoints.", true)
		return
	}
	elStart.Set("disabled", false)
	setStatus(fmt.Sprintf("Paired %04x:%04x (%s). Choose mode, queue depth, payload, and click Start.",
		summary.VendorID, summary.ProductID, summary.Product), false)
}

func readConfigDescriptor(sess *webusb.Session) []byte {
	hdr := make([]byte, 9)
	n, code, err := sess.Control(usb.Setup{
		RequestType: 0x80,
		Request:     0x06,
		Value:       0x0200, // CONFIGURATION, index 0
		Length:      9,
	}, hdr)
	if err != nil || code != usb.OK || n < 4 {
		return nil
	}
	total := int(hdr[2]) | int(hdr[3])<<8
	if total < 9 || total > 4096 {
		return nil
	}
	buf := make([]byte, total)
	n, code, err = sess.Control(usb.Setup{
		RequestType: 0x80,
		Request:     0x06,
		Value:       0x0200,
		Length:      uint16(total),
	}, buf)
	if err != nil || code != usb.OK || n < 9 {
		return nil
	}
	return buf[:n]
}

func handleRun() {
	modeIdx, _ := strconv.Atoi(elMode.Get("value").String())
	if modeIdx < 0 || modeIdx >= len(targets) {
		return
	}
	target := targets[modeIdx]

	qd, _ := strconv.Atoi(elQD.Get("value").String())
	if qd < 1 {
		qd = 1
	}
	if qd > 16 {
		qd = 16
	}
	reqPayload, _ := strconv.Atoi(elPayload.Get("value").String())
	durSec, _ := strconv.Atoi(elDur.Get("value").String())

	bufLen, isoPackets := ComputeTransferGeometry(target, reqPayload, maxISOPackets)

	running.Store(true)
	stopFlag.Store(false)
	elPair.Set("disabled", true)
	elStart.Set("disabled", true)
	elStop.Set("disabled", false)
	elMode.Set("disabled", true)
	elQD.Set("disabled", true)
	elPayload.Set("disabled", true)
	elDur.Set("disabled", true)
	defer func() {
		running.Store(false)
		elPair.Set("disabled", false)
		elStart.Set("disabled", false)
		elStop.Set("disabled", true)
		elMode.Set("disabled", false)
		elQD.Set("disabled", false)
		elPayload.Set("disabled", false)
		elDur.Set("disabled", false)
	}()

	setStatus(fmt.Sprintf("Running %s — QD=%d × %s (ISO pkts=%d)…",
		target.Mode, qd, formatBytes(uint64(bufLen)), isoPackets), false)

	sess, err := usbHost.Open(pairedID, webusb.SessionOptions{
		MaxTransfers:  qd,
		MaxIsoPackets: isoPackets,
	})
	if err != nil {
		setStatus("Open failed: "+err.Error(), true)
		return
	}
	defer func() { _ = sess.Close() }()

	claim, err := sess.ClaimInterface(target.Interface)
	if err != nil {
		setStatus("ClaimInterface failed: "+err.Error(), true)
		return
	}
	defer func() { _ = sess.ReleaseInterface(claim) }()

	if target.Alternate != 0 {
		claim, err = sess.SelectAlternate(claim, target.Alternate)
		if err != nil {
			setStatus("SelectAlternate failed: "+err.Error(), true)
			return
		}
	}

	epID, err := sess.BindEndpoint(claim, target.Endpoint)
	if err != nil {
		setStatus("BindEndpoint failed: "+err.Error(), true)
		return
	}

	// Allocate bounded, non-overlapping buffers for host.Stream + usb.Pool.
	backing := make([]byte, qd*bufLen)
	buffers := make([][]byte, qd)
	for i := 0; i < qd; i++ {
		buffers[i] = backing[i*bufLen : (i+1)*bufLen]
		if !target.Mode.IsIn() {
			for j := range buffers[i] {
				buffers[i][j] = byte(i + j)
			}
		}
	}
	slots := make([]host.StreamSlot, qd)
	submitAt := make([]float64, qd)
	rt := sess.Runtime()

	var stream host.Stream
	code := stream.Init(
		rt.Pool,
		slots,
		buffers,
		func(idx int, buf []byte) (usb.Token, usb.Code) {
			submitAt[idx] = perfNow()
			return rt.Submit(epID, buf, isoPackets)
		},
		func(tok usb.Token) usb.Code {
			return rt.Cancel(tok)
		},
	)
	if code != usb.OK {
		setStatus(fmt.Sprintf("Stream.Init failed: %v", code), true)
		return
	}

	var stats Stats
	startMS := perfNow()
	stats.Reset(startMS)
	lastTickMS := startMS

	if code := stream.Start(); code != usb.OK {
		setStatus(fmt.Sprintf("Stream.Start failed: %v", code), true)
		return
	}

	var pktBuf []usb.PacketResult
	if isoPackets > 0 {
		pktBuf = make([]usb.PacketResult, isoPackets)
	}

	findSlot := func(buf []byte) int {
		if len(buf) == 0 {
			return 0
		}
		p := &buf[0]
		for i := range buffers {
			if len(buffers[i]) > 0 && &buffers[i][0] == p {
				return i
			}
		}
		return 0
	}

	stopping := false
	for {
		st := stream.Snapshot()
		if stopping && st.Pending == 0 && st.Ready == 0 && st.Held == 0 {
			break
		}

		if sess.Drain() == 0 && st.Pending > 0 {
			_ = sess.Wait()
		}
		_, _ = stream.Pump()

		nowMS := perfNow()
		if !stopping {
			if stopFlag.Load() || (durSec > 0 && (nowMS-startMS) >= float64(durSec)*1000.0) {
				stopping = true
				_ = stream.Stop()
			}
		}

		for {
			comp, c := stream.Next(pktBuf)
			if c != usb.OK {
				break
			}
			idx := findSlot(comp.Buffer)
			latUS := (nowMS - submitAt[idx]) * 1000.0
			stats.Record(comp.Result.Bytes, comp.Result.Status, latUS, comp.Result.Packets)
			if rc := stream.Release(comp.Ticket); rc != usb.OK && !stopping {
				stopping = true
				_ = stream.Stop()
			}
		}

		if nowMS-lastTickMS >= 100.0 {
			stats.Tick(nowMS)
			elDash.Set("innerHTML", RenderHTML(&stats, nowMS, target, qd, bufLen, isoPackets))
			lastTickMS = nowMS
		}
	}

	endMS := perfNow()
	stats.Tick(endMS)
	elDash.Set("innerHTML", RenderHTML(&stats, endMS, target, qd, bufLen, isoPackets))
	setStatus(fmt.Sprintf("Done — avg %.3f MB/s (%s across %d transfers, %d errors).",
		stats.AvgMBs(endMS), formatBytes(stats.TotalBytes), stats.TotalTransfers, stats.Errors), false)
	js.Global().Get("window").Set("__softusbBenchResult", map[string]any{
		"bytes":     int(stats.TotalBytes),
		"transfers": int(stats.TotalTransfers),
		"errors":    int(stats.Errors),
		"avgMBs":    stats.AvgMBs(endMS),
	})
}
