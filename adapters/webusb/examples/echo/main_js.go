//go:build js && wasm

package main

import (
	"fmt"
	"syscall/js"

	"github.com/ardnew/softusb/adapters/webusb"
	"github.com/ardnew/softusb/usb"
)

var (
	host           *webusb.Host
	logElement     js.Value
	connectButton  js.Value
	connectHandler js.Func
)

func logf(format string, args ...any) {
	logElement.Set("textContent", logElement.Get("textContent").String()+fmt.Sprintf(format, args...)+"\n")
}

func main() {
	logElement = js.Global().Get("document").Call("getElementById", "log")
	connectButton = js.Global().Get("document").Call("getElementById", "connect")

	var err error
	host, err = webusb.NewHost(webusb.Options{})
	if err != nil {
		logf("Create host: %v", err)
		js.Global().Get("window").Set("__softusbReady", true)
		select {}
	}
	devices, err := host.Discover()
	if err != nil {
		logf("Discover: %v", err)
	} else {
		logf("Discovered %d device(s)", len(devices))
	}
	js.Global().Get("window").Set("__softusbReady", true)

	clicks := make(chan struct{}, 1)
	connectHandler = js.FuncOf(func(this js.Value, args []js.Value) any {
		select {
		case clicks <- struct{}{}:
		default:
		}
		return nil
	})
	connectButton.Call("addEventListener", "click", connectHandler)
	for range clicks {
		connectButton.Set("disabled", true)
		if err := echo(); err != nil {
			logf("Echo failed: %v", err)
		}
		connectButton.Set("disabled", false)
	}
}

func echo() (err error) {
	info, err := host.RequestDevice([]webusb.DeviceFilter{{ClassCode: 0xFF, HasClassCode: true}})
	if err != nil {
		return err
	}
	deviceInfo, err := host.Inspect(info.ID)
	if err != nil {
		return err
	}
	devices, err := awaitDevices()
	if err != nil {
		return err
	}
	var native js.Value
	for i := 0; i < devices.Length(); i++ {
		candidate := devices.Index(i)
		if candidate.Get("vendorId").Int() == int(deviceInfo.VendorID) && candidate.Get("productId").Int() == int(deviceInfo.ProductID) {
			native = candidate
			break
		}
	}
	if !native.Truthy() {
		return fmt.Errorf("selected device not found in navigator.usb.getDevices")
	}

	session, err := host.Open(info.ID, webusb.SessionOptions{MaxTransfers: 2})
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := session.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	claim, err := session.ClaimInterface(0)
	if err != nil {
		return err
	}
	configuration := native.Get("configuration")
	if configuration.IsNull() || configuration.IsUndefined() {
		return fmt.Errorf("device has no active configuration")
	}
	interfaces := configuration.Get("interfaces")
	var alternate js.Value
	for i := 0; i < interfaces.Length(); i++ {
		iface := interfaces.Index(i)
		if iface.Get("interfaceNumber").Int() != 0 {
			continue
		}
		alternates := iface.Get("alternates")
		for j := 0; j < alternates.Length(); j++ {
			if alternates.Index(j).Get("alternateSetting").Int() == 0 {
				alternate = alternates.Index(j)
				break
			}
		}
		break
	}
	if !alternate.Truthy() {
		return fmt.Errorf("interface 0 alternate 0 not found")
	}
	endpoints := alternate.Get("endpoints")
	var outAddress, inAddress usb.EndpointAddress
	for i := 0; i < endpoints.Length(); i++ {
		endpoint := endpoints.Index(i)
		if endpoint.Get("type").String() != "bulk" {
			continue
		}
		address := usb.EndpointAddress(endpoint.Get("endpointNumber").Int())
		if endpoint.Get("direction").String() == "out" && outAddress == 0 {
			outAddress = address
		} else if endpoint.Get("direction").String() == "in" && inAddress == 0 {
			inAddress = address | 0x80
		}
	}
	if outAddress == 0 || inAddress == 0 {
		return fmt.Errorf("interface 0 needs bulk OUT and IN endpoints")
	}
	outID, err := session.BindEndpoint(claim, outAddress)
	if err != nil {
		return err
	}
	inID, err := session.BindEndpoint(claim, inAddress)
	if err != nil {
		return err
	}

	payload := []byte("softusb WebUSB echo")
	outToken, code := session.Runtime().Submit(outID, append([]byte(nil), payload...), 0)
	if code != usb.OK {
		return fmt.Errorf("submit bulk OUT: %v", code)
	}
	inToken, code := session.Runtime().Submit(inID, make([]byte, len(payload)), 0)
	if code != usb.OK {
		return fmt.Errorf("submit bulk IN: %v", code)
	}
	for {
		if code := session.Wait(); code != usb.OK {
			return fmt.Errorf("wait: %v", code)
		}
		_, outCode := session.Runtime().Pool.Peek(outToken)
		_, inCode := session.Runtime().Pool.Peek(inToken)
		if outCode == usb.OK && inCode == usb.OK {
			break
		}
		if (outCode != usb.OK && outCode != usb.InvalidState) || (inCode != usb.OK && inCode != usb.InvalidState) {
			return fmt.Errorf("completion unavailable: OUT %v, IN %v", outCode, inCode)
		}
	}
	out, code := session.Runtime().Pool.Take(outToken, nil)
	if code != usb.OK {
		return fmt.Errorf("take bulk OUT: %v", code)
	}
	in, code := session.Runtime().Pool.Take(inToken, nil)
	if code != usb.OK {
		return fmt.Errorf("take bulk IN: %v", code)
	}
	if out.Result.Status != usb.OK || in.Result.Status != usb.OK {
		return fmt.Errorf("transfer status: OUT %v, IN %v", out.Result.Status, in.Result.Status)
	}
	logf("Echo: %q", string(in.Buffer[:in.Result.Bytes]))
	return nil
}

func awaitDevices() (js.Value, error) {
	type result struct {
		value js.Value
		err   error
	}
	done := make(chan result, 1)
	resolve := js.FuncOf(func(this js.Value, args []js.Value) any {
		done <- result{value: args[0]}
		return nil
	})
	reject := js.FuncOf(func(this js.Value, args []js.Value) any {
		done <- result{err: fmt.Errorf("navigator.usb.getDevices rejected")}
		return nil
	})
	promise := js.Global().Get("navigator").Get("usb").Call("getDevices")
	promise.Call("then", resolve, reject)
	resultValue := <-done
	resolve.Release()
	reject.Release()
	return resultValue.value, resultValue.err
}
