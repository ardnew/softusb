//go:build js && wasm

package webusb

import (
	"syscall/js"

	"github.com/ardnew/softusb/adapters/webusb/internal"
	"github.com/ardnew/softusb/usb"
)

func navigatorUSB() js.Value {
	navigator := js.Global().Get("navigator")
	if navigator.IsUndefined() || navigator.IsNull() {
		return js.Undefined()
	}
	return navigator.Get("usb")
}

func awaitPromise(promise js.Value) (js.Value, error) {
	result := make(chan struct {
		value js.Value
		err   error
	}, 1)

	var then, catch js.Func
	settled := false
	finish := func(value js.Value, err error) {
		if settled {
			return
		}
		settled = true
		then.Release()
		catch.Release()
		result <- struct {
			value js.Value
			err   error
		}{value, err}
	}
	then = js.FuncOf(func(_ js.Value, args []js.Value) any {
		value := js.Undefined()
		if len(args) > 0 {
			value = args[0]
		}
		finish(value, nil)
		return nil
	})
	catch = js.FuncOf(func(_ js.Value, args []js.Value) any {
		value := js.Undefined()
		if len(args) > 0 {
			value = args[0]
		}
		err := parseDOMException("promise", value)
		finish(js.Undefined(), err)
		return nil
	})

	promise.Call("then", then).Call("catch", catch)
	out := <-result
	return out.value, out.err
}

func parseDOMException(operation string, value js.Value) error {
	name := jsStringProperty(value, "name")
	message := jsStringProperty(value, "message")
	_, cause := internal.DOMExceptionStatus(name)
	return NativeError{Operation: operation, Name: name, Message: message, Cause: cause}
}

func bytesToJS(src []byte) js.Value {
	array := js.Global().Get("Uint8Array").New(len(src))
	if len(src) != 0 {
		js.CopyBytesToJS(array, src)
	}
	return array
}

func intsToJS(src []int) js.Value {
	arr := js.Global().Get("Array").New(len(src))
	for i, v := range src {
		arr.SetIndex(i, v)
	}
	return arr
}

func dataViewToBytes(dst []byte, view js.Value) int {
	if view.IsUndefined() || view.IsNull() || len(dst) == 0 {
		return 0
	}
	length := view.Get("byteLength").Int()
	if length > len(dst) {
		length = len(dst)
	}
	if length <= 0 {
		return 0
	}
	start := view.Get("byteOffset").Int()
	buffer := view.Get("buffer")
	bytes := js.Global().Get("Uint8Array").New(buffer, start, length)
	return js.CopyBytesToGo(dst[:length], bytes)
}

func toControlSetup(setup usb.Setup) js.Value {
	requestType := "standard"
	switch (setup.RequestType >> 5) & 0x03 {
	case 1:
		requestType = "class"
	case 2:
		requestType = "vendor"
	}
	recipient := "other"
	switch setup.RequestType & 0x1f {
	case 0:
		recipient = "device"
	case 1:
		recipient = "interface"
	case 2:
		recipient = "endpoint"
	}
	object := js.Global().Get("Object").New()
	object.Set("requestType", requestType)
	object.Set("recipient", recipient)
	object.Set("request", setup.Request)
	object.Set("value", setup.Value)
	object.Set("index", setup.Index)
	return object
}

func filterToJS(filter DeviceFilter) js.Value {
	object := js.Global().Get("Object").New()
	if filter.HasVendorID {
		object.Set("vendorId", filter.VendorID)
	}
	if filter.HasProductID {
		object.Set("productId", filter.ProductID)
	}
	if filter.HasClassCode {
		object.Set("classCode", filter.ClassCode)
	}
	if filter.HasSubclassCode {
		object.Set("subclassCode", filter.SubclassCode)
	}
	if filter.HasProtocolCode {
		object.Set("protocolCode", filter.ProtocolCode)
	}
	if filter.SerialNumber != "" {
		object.Set("serialNumber", filter.SerialNumber)
	}
	return object
}

func summarizeJSDevice(id DeviceID, device js.Value) DeviceSummary {
	return DeviceSummary{
		ID:                 id,
		VendorID:           uint16(jsUintProperty(device, "vendorId")),
		ProductID:          uint16(jsUintProperty(device, "productId")),
		USBVersionMajor:    uint8(jsUintProperty(device, "usbVersionMajor")),
		USBVersionMinor:    uint8(jsUintProperty(device, "usbVersionMinor")),
		USBVersionSubminor: uint8(jsUintProperty(device, "usbVersionSubminor")),
		DeviceClass:        uint8(jsUintProperty(device, "deviceClass")),
		DeviceSubclass:     uint8(jsUintProperty(device, "deviceSubclass")),
		DeviceProtocol:     uint8(jsUintProperty(device, "deviceProtocol")),
		Manufacturer:       jsStringProperty(device, "manufacturerName"),
		Product:            jsStringProperty(device, "productName"),
		Serial:             jsStringProperty(device, "serialNumber"),
		Opened:             jsBoolProperty(device, "opened"),
		ConfigurationValue: jsConfigurationValue(device),
	}
}

func jsStringProperty(value js.Value, name string) string {
	if value.IsUndefined() || value.IsNull() {
		return ""
	}
	property := value.Get(name)
	if property.IsUndefined() || property.IsNull() {
		return ""
	}
	return property.String()
}

func jsUintProperty(value js.Value, name string) uint32 {
	if value.IsUndefined() || value.IsNull() {
		return 0
	}
	property := value.Get(name)
	if property.IsUndefined() || property.IsNull() {
		return 0
	}
	return uint32(property.Int())
}

func jsBoolProperty(value js.Value, name string) bool {
	if value.IsUndefined() || value.IsNull() {
		return false
	}
	property := value.Get(name)
	return !property.IsUndefined() && !property.IsNull() && property.Bool()
}

func jsConfigurationValue(device js.Value) uint8 {
	if device.IsUndefined() || device.IsNull() {
		return 0
	}
	configuration := device.Get("configuration")
	if configuration.IsUndefined() || configuration.IsNull() {
		return 0
	}
	return uint8(jsUintProperty(configuration, "configurationValue"))
}

var _ error = NativeError{}
